package remote

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hirochachacha/go-smb2/v2/x/protocol"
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

// tcpSession is a session's stream over a loopback TCP connection, as
// go-smb2 gets it, and the peer's end.
func tcpSession(t *testing.T) (client tcpSessionConn, peer net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	nc, err := tcp(l.Addr().String())(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	peer, err = l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	sc := &sessionConn{Conn: nc, silence: &silence{log: slog.New(slog.DiscardHandler)}}
	client, ok := sc.stream().(tcpSessionConn)
	if !ok {
		t.Fatalf("go-smb2 gets a %T for a TCP connection, want a tcpSessionConn", sc.stream())
	}
	return client, peer
}

// writeCounter counts the calls of Write.
type writeCounter struct {
	tcpSessionConn
	writes int
}

func (c *writeCounter) Write(p []byte) (int, error) {
	c.writes++
	return c.tcpSessionConn.Write(p)
}

// Over TCP, net sends a request's length prefix and body as one batch: it
// calls Write for each only if the connection cannot take a batch.
func TestTCPRequestIsOneBatch(t *testing.T) {
	client, peer := tcpSession(t)
	c := &writeCounter{tcpSessionConn: client}
	request := net.Buffers{[]byte("\x00\x00\x00\x04"), []byte("body")}
	if n, err := request.WriteTo(c); n != 8 || err != nil {
		t.Fatalf("WriteTo: got %d, %v", n, err)
	}
	if c.writes != 0 {
		t.Errorf("net called Write %d times, want one batch", c.writes)
	}
	got := make([]byte, 8)
	if _, err := io.ReadFull(peer, got); err != nil || string(got) != "\x00\x00\x00\x04body" {
		t.Errorf("the peer got %q, %v", got, err)
	}
}

// A stream that is not TCP goes to go-smb2 as the plain sessionConn.
func TestOtherStreamIsPlain(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	sc := &sessionConn{Conn: a}
	if got := sc.stream(); got != net.Conn(sc) {
		t.Errorf("got a %T, want the sessionConn", got)
	}
}

// A batched write over TCP bypasses sessionConn's Write. Silence ends one
// all the same, with an error that counts as a lost session.
func TestSilenceEndsBatchedWrite(t *testing.T) {
	client, peer := tcpSession(t)
	quiet := client.session.silence
	quiet.start()
	defer quiet.stop()
	quiet.opened(client.session)
	sent := make(chan error, 1)
	go func() {
		// The peer reads one byte, so a write stops partway once the
		// system's buffers are full. Only an error ends the loop, however
		// much they hold.
		body := make([]byte, 64<<20)
		for {
			b := net.Buffers{[]byte("\x00\x00\x00\x00"), body}
			if _, err := b.WriteTo(client); err != nil {
				sent <- err
				return
			}
		}
	}()
	if _, err := io.ReadFull(peer, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	// Pretend the 30 seconds have passed.
	quiet.mu.Lock()
	quiet.last = quiet.last.Add(-silenceLimit)
	quiet.mu.Unlock()
	quiet.expire()
	err := await(t, sent, 10*time.Second, "the write")
	if !errors.Is(err, net.ErrClosed) {
		t.Errorf("got %v, want the error of a closed connection", err)
	}
	// go-smb2 reports a failed send this way.
	if !Lost(&protocol.TransportError{Err: err}) {
		t.Errorf("%v does not count as a lost session", err)
	}
}
