package remote

// These tests have the scripted peer of smb_wire_test.go stay connected but
// send nothing, or send slowly. Time is the synctest bubble's.

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hirochachacha/go-smb2/v2/x/wire"
)

const silentText = "the telescope sent nothing for 30 seconds"

// routes are the two ways to open a session over a stream.
var routes = map[string]func(p *peer, ctx context.Context, conn Conn) (*SMB, error){
	"Dial": func(p *peer, ctx context.Context, conn Conn) (*SMB, error) {
		d := newDialer()
		d.Credentials = testCredentials{}
		return dial(ctx, wireEndpoint, conn, d, p.log)
	},
	"DialVia": (*peer).dialVia,
}

// sendNow makes the peer write its replies with send from the next on.
func (p *peer) sendNow(send func(net.Conn, []byte) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.send = send
}

// checkSilent checks that done delivers the loss of the session exactly 30
// seconds after start.
func checkSilent(t *testing.T, done <-chan error, start time.Time) {
	t.Helper()
	err := await(t, done, time.Minute, "the call")
	if !Lost(err) || !strings.Contains(err.Error(), silentText) {
		t.Errorf("got %v, want a lost session saying %q", err, silentText)
	}
	if d := time.Since(start); d != silenceLimit {
		t.Errorf("the call ended after %v, want %v", d, silenceLimit)
	}
}

// Every call that waits on a telescope that sends nothing ends after 30
// seconds with the session lost, and the stream is closed once.
func TestSilentCalls(t *testing.T) {
	const name = "MyWorks/a.fit"
	// onFile is a call on a file opened before the peer goes silent.
	onFile := func(call func(File) error) func(*testing.T, *SMB) func() error {
		return func(t *testing.T, s *SMB) func() error {
			f, err := s.Open(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			return func() error { return call(f) }
		}
	}
	onSession := func(call func(context.Context, *SMB) error) func(*testing.T, *SMB) func() error {
		return func(t *testing.T, s *SMB) func() error {
			return func() error { return call(t.Context(), s) }
		}
	}
	walk := onSession(func(ctx context.Context, s *SMB) error { _, err := s.Walk(ctx, nil, nil); return err })
	readDir := onSession(func(ctx context.Context, s *SMB) error { _, err := s.ReadDir(ctx, "MyWorks"); return err })
	for _, tc := range []struct {
		name string
		hold wire.Command
		file string // the peer's one name; "" is the share root
		call func(*testing.T, *SMB) func() error
	}{
		{"Walk/open", wire.SMB2_CREATE, "", walk},
		{"Walk/list", wire.SMB2_QUERY_DIRECTORY, "", walk},
		{"ReadDir/open", wire.SMB2_CREATE, "MyWorks", readDir},
		{"ReadDir/list", wire.SMB2_QUERY_DIRECTORY, "MyWorks", readDir},
		{"Open", wire.SMB2_CREATE, `MyWorks\a.fit`, onSession(func(ctx context.Context, s *SMB) error {
			_, err := s.Open(ctx, name)
			return err
		})},
		{"Stat", wire.SMB2_QUERY_INFO, `MyWorks\a.fit`, onFile(func(f File) error { _, err := f.Stat(); return err })},
		{"Seek", wire.SMB2_QUERY_INFO, `MyWorks\a.fit`, onFile(func(f File) error { _, err := f.Seek(0, io.SeekEnd); return err })},
		{"Read", wire.SMB2_READ, `MyWorks\a.fit`, onFile(func(f File) error { _, err := f.Read(make([]byte, 5)); return err })},
		{"WriteTo", wire.SMB2_READ, `MyWorks\a.fit`, onFile(func(f File) error { _, err := f.WriteTo(io.Discard); return err })},
		{"Close", wire.SMB2_CLOSE, `MyWorks\a.fit`, onFile(File.Close)},
		{"RemoveFile", wire.SMB2_CREATE, `MyWorks\a.fit`, onSession(func(ctx context.Context, s *SMB) error {
			return (&SMBRemover{s}).RemoveFile(ctx, Entry{Path: name, Kind: Regular})
		})},
		{"RemoveDir", wire.SMB2_CREATE, `MyWorks\a.fit`, onSession(func(ctx context.Context, s *SMB) error {
			return (&SMBRemover{s}).RemoveDir(ctx, "MyWorks")
		})},
	} {
		for route, dial := range routes {
			t.Run(tc.name+"/"+route, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := startPeer(t, &peer{file: tc.file, data: []byte("hello"), dir: !strings.HasSuffix(tc.file, ".fit")})
					defer p.stop()
					conn, spy, _ := p.viaConn()
					s, err := dial(p, t.Context(), conn)
					if err != nil {
						t.Fatal(err)
					}
					call := tc.call(t, s)
					p.holdNow(tc.hold)
					start := time.Now()
					done := make(chan error, 1)
					go func() { done <- call() }()
					p.awaitHeld(t)
					checkSilent(t, done, start)
					if _, err := s.Open(t.Context(), name); !Lost(err) {
						t.Errorf("a later Open: got %v, want a lost session", err)
					}
					_ = s.Close()
					if n := spy.closes.Load(); n != 1 {
						t.Errorf("stream closed %d times, want 1", n)
					}
				})
			})
		}
	}
}

// A telescope that goes silent during the login or the mount fails the dial
// after 30 seconds, and Reach too.
func TestSilentDial(t *testing.T) {
	dials := map[string]func(p *peer, ctx context.Context, conn Conn) error{
		"Reach": func(_ *peer, ctx context.Context, conn Conn) error {
			d := newDialer()
			d.Credentials = testCredentials{}
			return reach(ctx, wireEndpoint, conn, d)
		},
	}
	for route, dial := range routes {
		dials[route] = func(p *peer, ctx context.Context, conn Conn) error { _, err := dial(p, ctx, conn); return err }
	}
	for _, hold := range []wire.Command{wire.SMB2_NEGOTIATE, wire.SMB2_SESSION_SETUP, wire.SMB2_TREE_CONNECT} {
		for name, dial := range dials {
			if name == "Reach" && hold == wire.SMB2_TREE_CONNECT {
				continue // Reach mounts nothing.
			}
			t.Run(hold.String()+"/"+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := startPeer(t, &peer{hold: []wire.Command{hold}})
					defer p.stop()
					conn, spy, _ := p.viaConn()
					start := time.Now()
					done := make(chan error, 1)
					go func() { done <- dial(p, t.Context(), conn) }()
					p.awaitHeld(t)
					checkSilent(t, done, start)
					synctest.Wait()
					if n := spy.closes.Load(); n != 1 {
						t.Errorf("stream closed %d times, want 1", n)
					}
				})
			})
		}
	}
}

// Opening the stream has its own limits: the time it takes is not the
// telescope's silence.
func TestSlowConnIsNotSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := startPeer(t, &peer{})
		defer p.stop()
		s, err := p.dialVia(t.Context(), func(context.Context) (net.Conn, error) {
			time.Sleep(5 * time.Minute)
			return p.client, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
	})
}

// A session with no call waiting lives on however long it is idle, between
// calls and with a file open, and is watched again at its next call.
func TestIdleSessionIsNotSilent(t *testing.T) {
	for route, dial := range routes {
		t.Run(route, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := startPeer(t, &peer{file: "a.fit", data: []byte("hello")})
				defer p.stop()
				s, err := dial(p, t.Context(), pipe(p.client))
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				time.Sleep(10 * time.Minute)
				f, err := s.Open(t.Context(), "a.fit")
				if err != nil {
					t.Fatalf("Open after 10 idle minutes: %v", err)
				}
				time.Sleep(10 * time.Minute)
				var b bytes.Buffer
				if _, err := f.WriteTo(&b); err != nil || b.String() != "hello" {
					t.Fatalf("WriteTo after 10 idle minutes: got %q, %v", b.String(), err)
				}
				time.Sleep(10 * time.Minute)
				p.holdNow(wire.SMB2_CLOSE)
				start := time.Now()
				done := make(chan error, 1)
				go func() { done <- f.Close() }()
				checkSilent(t, done, start)
			})
		})
	}
}

// Bytes that keep arriving, however slowly, keep the session: a reply that
// trickles in, and replies that each come 20 seconds after the last. A
// reply that stops partway loses it 30 seconds after its last byte.
func TestSlowTelescopeIsNotSilent(t *testing.T) {
	run := func(t *testing.T, data []byte, send func(net.Conn, []byte) error) (got []byte, took time.Duration, err error) {
		p := startPeer(t, &peer{file: "a.fit", data: data})
		defer p.stop()
		s := p.mustDial(t, t.Context())
		defer s.Close()
		f, err := s.Open(t.Context(), "a.fit")
		if err != nil {
			t.Fatal(err)
		}
		// The replies go out on their own goroutine: the peer reads on
		// meanwhile, as a server with a socket buffer would.
		frames := make(chan []byte, 64)
		quit, sent := make(chan struct{}), make(chan struct{})
		defer func() { close(quit); <-sent }()
		go func() {
			defer close(sent)
			for {
				select {
				case frame := <-frames:
					if send(p.conn, frame) != nil {
						return
					}
				case <-quit:
					return
				}
			}
		}()
		p.sendNow(func(_ net.Conn, frame []byte) error { frames <- frame; return nil })
		var b bytes.Buffer
		start := time.Now()
		_, err = f.WriteTo(&b)
		took = time.Since(start)
		p.sendNow(nil)
		return b.Bytes(), took, err
	}
	for _, tc := range []struct {
		name string
		data []byte
		send func(net.Conn, []byte) error
	}{
		{"within a reply", content(100), func(c net.Conn, frame []byte) error {
			for b := range slices.Chunk(frame, 20) {
				time.Sleep(20 * time.Second)
				if _, err := c.Write(b); err != nil {
					return err
				}
			}
			return nil
		}},
		{"between replies", content(8 * 65536), func(c net.Conn, frame []byte) error {
			time.Sleep(20 * time.Second)
			_, err := c.Write(frame)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got, took, err := run(t, tc.data, tc.send)
				if err != nil || !bytes.Equal(got, tc.data) {
					t.Errorf("WriteTo: got %d of %d bytes, %v", len(got), len(tc.data), err)
				}
				if took < 2*time.Minute {
					t.Errorf("the copy took %v, too short to test anything", took)
				}
			})
		})
	}
	t.Run("stopped within a reply", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, took, err := run(t, content(100), func(c net.Conn, frame []byte) error {
				time.Sleep(20 * time.Second)
				_, _ = c.Write(frame[:30])
				return io.EOF // send no more
			})
			if !Lost(err) || !strings.Contains(err.Error(), silentText) || took != 50*time.Second {
				t.Errorf("got %v after %v, want a lost session saying %q after 50s", err, took, silentText)
			}
		})
	})
}

// slowWriter takes a minute for each write.
type slowWriter struct {
	b       bytes.Buffer
	writes  int
	writing chan struct{} // closed at the first write
}

func (w *slowWriter) Write(p []byte) (int, error) {
	if w.writes++; w.writes == 1 {
		close(w.writing)
	}
	time.Sleep(time.Minute)
	return w.b.Write(p)
}

// A slow local writer is not the telescope's silence.
func TestSlowWriterIsNotSilence(t *testing.T) {
	for route, dial := range routes {
		t.Run(route, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				data := content(5 << 20)
				p := startPeer(t, &peer{file: "a.fit", data: data})
				defer p.stop()
				s, err := dial(p, t.Context(), pipe(p.client))
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				f, err := s.Open(t.Context(), "a.fit")
				if err != nil {
					t.Fatal(err)
				}
				w := &slowWriter{writing: make(chan struct{})}
				if _, err := f.WriteTo(w); err != nil || !bytes.Equal(w.b.Bytes(), data) {
					t.Errorf("WriteTo: got %d of %d bytes, %v", w.b.Len(), len(data), err)
				}
				if w.writes < 2 {
					t.Errorf("%d writes, want several, with reads between them", w.writes)
				}
				if err := f.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			})
		})
	}
}

// A slow local writer does not hide silence from another call.
func TestSlowWriterDoesNotHideSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := startPeer(t, &peer{file: "a.fit", data: []byte("hello")})
		defer p.stop()
		s := p.mustDial(t, t.Context())
		defer s.Close()
		f, err := s.Open(t.Context(), "a.fit")
		if err != nil {
			t.Fatal(err)
		}
		w := &slowWriter{writing: make(chan struct{})}
		copied := make(chan error, 1)
		go func() { _, err := f.WriteTo(w); copied <- err }()
		<-w.writing
		time.Sleep(10 * time.Second)
		p.holdNow(wire.SMB2_CREATE)
		start := time.Now()
		done := make(chan error, 1)
		go func() { _, err := s.Open(t.Context(), "a.fit"); done <- err }()
		checkSilent(t, done, start)
		_ = await(t, copied, 2*time.Minute, "WriteTo")
	})
}

// Canceling the Dial context during silence ends the call at once, not as
// silence.
func TestStopDuringSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := startPeer(t, &peer{file: "a.fit", data: []byte("hello")})
		defer p.stop()
		ctx, cancel := context.WithCancel(t.Context())
		s := p.mustDial(t, ctx)
		f, err := s.Open(ctx, "a.fit")
		if err != nil {
			t.Fatal(err)
		}
		p.holdNow(wire.SMB2_READ)
		done := make(chan error, 1)
		go func() { _, err := f.WriteTo(io.Discard); done <- err }()
		p.awaitHeld(t)
		time.Sleep(10 * time.Second)
		cancel()
		if err := await(t, done, time.Second, "WriteTo"); err == nil || strings.Contains(err.Error(), silentText) {
			t.Errorf("got %v, want an error that is not the silence", err)
		}
		_ = s.Close()
	})
}

// stuckConn is a connection whose Write returns only once release is
// closed, some time after Close, with the error of a closed connection.
type stuckConn struct {
	net.Conn
	release chan struct{}
	closes  atomic.Int32
}

func (c *stuckConn) Write([]byte) (int, error) { <-c.release; return 0, net.ErrClosed }
func (c *stuckConn) Close() error              { c.closes.Add(1); return nil }

// Whichever comes first, a close or the silence, is what a blocked send
// reports, however late it returns. After a close nothing starts the timer
// again.
func TestFirstCauseStands(t *testing.T) {
	for _, tc := range []struct {
		name  string
		close time.Duration
		want  error
	}{
		{"close, then silence", silenceLimit - time.Second, net.ErrClosed},
		{"silence, then close", silenceLimit + time.Second, errSilent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				quiet := &silence{log: slog.New(slog.DiscardHandler)}
				conn := &stuckConn{release: make(chan struct{})}
				sc := &sessionConn{Conn: conn, silence: quiet}
				quiet.start()
				quiet.opened(sc)
				sent := make(chan error, 1)
				go func() { _, err := sc.Write([]byte("request")); sent <- err }()
				time.Sleep(tc.close)
				_ = sc.Close()
				// Calls still come and go, and a last byte arrives.
				quiet.start()
				quiet.arrived()
				quiet.stop()
				quiet.stop()
				quiet.start()
				time.Sleep(2 * silenceLimit)
				close(conn.release)
				if err := <-sent; err != tc.want {
					t.Errorf("the send returned %v, want %v", err, tc.want)
				}
				if n := conn.closes.Load(); n != 1 {
					t.Errorf("connection closed %d times, want 1", n)
				}
				if quiet.timer.Stop() {
					t.Error("the timer was running after the close")
				}
			})
		})
	}
}

// SilentServer is a scripted server for the tests of package remote_test. It
// serves path, with data, or for path "" the share root, and goes silent at the first request of command
// hold, if hold is not 0; Held is closed then.
type SilentServer struct {
	Held <-chan struct{}
	Stop func()
	p    *peer
}

func NewSilentServer(t *testing.T, path, data string, hold wire.Command) *SilentServer {
	q := &peer{file: strings.ReplaceAll(path, "/", `\`), data: []byte(data), dir: path == ""}
	if hold != 0 {
		q.hold = []wire.Command{hold}
	}
	p := startPeer(t, q)
	return &SilentServer{Held: p.held, Stop: p.stop, p: p}
}

// Dial opens a session with the server, as DialVia does.
func (s *SilentServer) Dial(ctx context.Context) (*SMB, error) {
	return s.p.dialVia(ctx, pipe(s.p.client))
}
