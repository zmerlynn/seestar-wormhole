package remote

import (
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/copy/guard"
)

// silenceLimit is how long a call waits with nothing arriving from the
// telescope before the session is lost.
const silenceLimit = 30 * time.Second

// errSilent is why a session was lost to silence. It is a [net.Error], so
// it is classed as a timeout. go-smb2 wraps it in the error of each
// pending call, for which [Lost] is true. If a send over TCP was blocked,
// the calls get that send's error instead; see tcpSessionConn.
var errSilent net.Error = silentError{}

type silentError struct{}

func (silentError) Error() string   { return "the telescope sent nothing for 30 seconds" }
func (silentError) Timeout() bool   { return true }
func (silentError) Temporary() bool { return false }

// silence closes a session's connection once a call has waited on the
// telescope for silenceLimit with no byte arriving. go-smb2 itself times
// only a packet that has begun to arrive, and would wait forever for a
// reply that never starts, so silence times both.
//
// Only the time calls wait counts: with none waiting, the connection may
// be idle for as long as the server allows.
type silence struct {
	log *slog.Logger

	mu sync.Mutex
	// conn is the session's connection, nil until it is open and again from
	// when it is closed. Opening it has its own limits, so the time that takes
	// does not count.
	conn net.Conn
	// waiting counts the calls waiting on the telescope.
	waiting int
	// last is when a byte last arrived, the connection opened, or a call
	// began to wait with no other waiting, whichever is latest.
	last  time.Time
	timer *time.Timer // calls expire; nil until first needed
	lost  bool        // silence closed the connection
}

// start counts a call as waiting on the telescope, until stop.
func (s *silence) start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting++
	if s.waiting == 1 {
		s.restart()
	}
}

func (s *silence) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting--
	if s.waiting == 0 && s.timer != nil {
		s.timer.Stop()
	}
}

// pause runs f, the caller's own code, inside a call: the call does not
// wait on the telescope meanwhile, however long f takes.
func (s *silence) pause(f func()) {
	s.stop()
	defer s.start()
	f()
}

// opened starts watching conn.
func (s *silence) opened(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conn = conn
	s.restart()
}

// closing stops watching conn, which is about to be closed. If that is not
// for silence, silence is no longer what ended the connection, however long
// a call takes to return.
func (s *silence) closing(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != conn {
		return
	}
	s.conn = nil
	if s.timer != nil {
		s.timer.Stop()
	}
}

// restart measures the silence from now. The caller holds s.mu.
func (s *silence) restart() {
	s.last = time.Now()
	if s.waiting == 0 || s.conn == nil || s.lost {
		return
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(silenceLimit, s.expire)
		return
	}
	s.timer.Reset(silenceLimit)
}

// arrived notes that bytes arrived. The timer is left to find that out.
func (s *silence) arrived() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = time.Now()
}

// expire closes the connection if the silence has lasted silenceLimit, and
// otherwise waits for the rest of it.
func (s *silence) expire() {
	defer guard.Recover(s.log, "closing a silent device connection")
	s.mu.Lock()
	if s.waiting == 0 || s.conn == nil || s.lost {
		s.mu.Unlock()
		return
	}
	if left := silenceLimit - time.Since(s.last); left > 0 {
		s.timer.Reset(left)
		s.mu.Unlock()
		return
	}
	s.lost = true
	conn := s.conn
	s.mu.Unlock()
	_ = conn.Close()
}

// cause is err, from the connection, or errSilent if silence is what ended
// the connection.
func (s *silence) cause(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil && s.lost {
		return errSilent
	}
	return err
}

// sessionConn is a session's stream. It tells silence what arrives, and
// closes the stream once, however often it is closed.
type sessionConn struct {
	net.Conn
	silence *silence
	once    sync.Once
	err     error
}

func (c *sessionConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.silence.arrived()
	}
	return n, c.silence.cause(err)
}

func (c *sessionConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	return n, c.silence.cause(err)
}

// SetReadDeadline does nothing. go-smb2 sets one only while a packet
// arrives, for what silence times already, and does not move it for the
// bytes that complete the packet's header: a slow packet could time out
// with bytes still arriving.
func (c *sessionConn) SetReadDeadline(time.Time) error { return nil }

func (c *sessionConn) Close() error {
	c.once.Do(func() {
		c.silence.closing(c)
		c.err = c.Conn.Close()
	})
	return c.err
}

// stream is c as go-smb2 is to use it.
func (c *sessionConn) stream() net.Conn {
	if tc, ok := c.Conn.(*net.TCPConn); ok {
		return tcpSessionConn{tc, c}
	}
	return c
}

// tcpSessionConn is a sessionConn over TCP. Embedding the [net.TCPConn]
// promotes the unexported method [net.Buffers] needs to send a request's
// length prefix and body in one write. Such a write bypasses Write, so one
// that silence ends fails with [net.ErrClosed] in place of errSilent; Lost
// is true for both. go-smb2 reads and closes only through session.
type tcpSessionConn struct {
	*net.TCPConn
	session *sessionConn
}

func (c tcpSessionConn) Read(p []byte) (int, error)        { return c.session.Read(p) }
func (c tcpSessionConn) Write(p []byte) (int, error)       { return c.session.Write(p) }
func (c tcpSessionConn) SetReadDeadline(t time.Time) error { return c.session.SetReadDeadline(t) }
func (c tcpSessionConn) Close() error                      { return c.session.Close() }

// pausingWriter is w for a call that reads from the telescope into it: a
// slow w is not the telescope's silence.
type pausingWriter struct {
	w       io.Writer
	silence *silence
}

func (p pausingWriter) Write(b []byte) (n int, err error) {
	p.silence.pause(func() { n, err = p.w.Write(b) })
	return n, err
}
