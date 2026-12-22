package remote

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestDialErrorsNameTheEndpoint checks that a failed dial names the
// endpoint it dialed, so a log of it says which telescope didn't answer.
func TestDialErrorsNameTheEndpoint(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := l.Addr().String()
	l.Close()
	if _, err := Dial(t.Context(), endpoint, nil); err == nil || !strings.Contains(err.Error(), endpoint) {
		t.Fatalf("Dial error %v, want one naming %s", err, endpoint)
	}
	if err := Reach(t.Context(), endpoint); err == nil || !strings.Contains(err.Error(), endpoint) {
		t.Fatalf("Reach error %v, want one naming %s", err, endpoint)
	}
}

// tcpPeer starts p behind a loopback listener and opens a session with it
// as Dial does. wrap, if not nil, wraps the peer's end. raw is the
// client's end.
func tcpPeer(t *testing.T, p *peer, wrap func(net.Conn) net.Conn) (s *SMB, raw *net.TCPConn) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	d := newDialer()
	d.Credentials = testCredentials{}
	conn := func(ctx context.Context) (net.Conn, error) {
		nc, err := tcp(l.Addr().String())(ctx)
		if err != nil {
			return nil, err
		}
		raw = nc.(*net.TCPConn)
		p.conn, err = l.Accept()
		if err != nil {
			return nil, err
		}
		if wrap != nil {
			p.conn = wrap(p.conn)
		}
		startPeer(t, p)
		t.Cleanup(p.stop)
		return nc, nil
	}
	s, err = dial(t.Context(), l.Addr().String(), conn, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, raw
}

// frameReader reads from Conn as much as has arrived, and notes whether
// that is ever anything but one whole frame.
type frameReader struct {
	net.Conn
	t    *testing.T
	left []byte
}

func (c *frameReader) Read(p []byte) (int, error) {
	if len(c.left) == 0 {
		buf := make([]byte, 1<<16)
		n, err := c.Conn.Read(buf)
		if err != nil {
			return 0, err
		}
		c.left = buf[:n]
		if n < 4 || int(binary.BigEndian.Uint32(c.left)) != n-4 {
			c.t.Errorf("read %d bytes starting % x, want one whole request", n, c.left[:min(n, 4)])
		}
	}
	n := copy(p, c.left)
	c.left = c.left[n:]
	return n, nil
}

// Over TCP each request, its length prefix included, leaves in one write.
// Each waits for the reply to the one before, so the peer reads it alone.
func TestTCPRequestIsOneWrite(t *testing.T) {
	p := &peer{file: "a.fit", data: []byte("hello")}
	s, _ := tcpPeer(t, p, func(c net.Conn) net.Conn { return &frameReader{Conn: c, t: t} })
	defer s.Close()
	for range 20 {
		f, err := s.Open(t.Context(), "a.fit")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// blockedInWritev reports whether a goroutine waits for room to send in a
// batched write.
func blockedInWritev() bool {
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	for g := range bytes.SplitSeq(stacks, []byte("\n\n")) {
		if bytes.Contains(g, []byte("(*FD).Writev(")) && bytes.Contains(g, []byte(".waitWrite(")) {
			return true
		}
	}
	return false
}

// A request blocked in its write over TCP, which bypasses sessionConn's
// Write, ends with the session lost once the connection is silent.
func TestSilenceEndsBlockedTCPWrite(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("fills the socket's buffers, which other systems size differently")
	}
	p := &peer{file: "a.fit", data: []byte("hello")}
	s, raw := tcpPeer(t, p, nil)
	defer s.Close()
	// The peer stops at its next reply, and reads nothing more.
	quit, stuck := make(chan struct{}), make(chan struct{})
	defer close(quit)
	p.sendNow(func(net.Conn, []byte) error { close(stuck); <-quit; return io.EOF })
	open := func() <-chan error {
		done := make(chan error, 1)
		go func() { _, err := s.Open(t.Context(), "a.fit"); done <- err }()
		return done
	}
	first := open()
	<-stuck
	// Fill the buffers: a write that times out may have sent part, and the
	// peer's side may yet take more.
	for full := 0; full < 2; {
		_ = raw.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		n, err := raw.Write(make([]byte, 1<<16))
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
		if full++; n > 0 {
			full = 0
		}
	}
	second := open()
	for deadline := time.Now().Add(10 * time.Second); !blockedInWritev(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no request blocked in a batched write")
		}
	}
	// Pretend the 30 seconds have passed.
	s.silence.mu.Lock()
	s.silence.last = s.silence.last.Add(-silenceLimit)
	s.silence.mu.Unlock()
	s.silence.expire()
	for name, done := range map[string]<-chan error{"the waiting call": first, "the blocked call": second} {
		err := await(t, done, 10*time.Second, name)
		if !Lost(err) {
			t.Errorf("%s: got %v, want a lost session", name, err)
		}
	}
}
