package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hirochachacha/go-smb2/v2/x/protocol"

	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
)

// A pass that loses its session dials again without logging another
// connect or listing: the reconnect has its own line. Here the file
// times out on every session, so its second attempt fails it, and the
// session that cut it off is replaced again for the next file.
func TestSyncReconnects(t *testing.T) {
	old := time.Now().Add(-time.Hour)
	timeout := &protocol.TransportError{Err: &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ETIMEDOUT)}}
	dev := newDevice()
	dev.set("MyWorks/a.fit", "abc", old)
	dev.set("MyWorks/b.fit", "abc", old)
	dev.faults = map[string]remote.Fault{"MyWorks/a.fit": {After: 1, ReadErr: timeout}}
	dev.use(t)
	dest := t.TempDir()
	code, _, stderr := invoke(t, "sync", "--endpoint", "h:445", "--dest", dest, "--history-dir", t.TempDir(), "--once", "--workers", "1")
	if code != exitFailure {
		t.Errorf("code=%d, want %d", code, exitFailure)
	}
	for line, n := range map[string]int{
		`msg=connecting `:     1,
		`"listing the share"`: 1,
		`level=WARN msg="connection lost; reconnecting" path=MyWorks/a.fit bytes=1 size=3 reconnect=1 error=`: 1,
		`level=WARN msg="connection lost; reconnecting" path=MyWorks/a.fit bytes=1 size=3 reconnect=2 error=`: 1,
		`level=WARN msg="file failed" path=MyWorks/a.fit `:                                                    1,
		`msg="file copied" path=MyWorks/b.fit `:                                                               1,
	} {
		if got := strings.Count(stderr, line); got != n {
			t.Errorf("%d lines with %q, want %d:\n%s", got, line, n, stderr)
		}
	}
	if dials, closes := dev.counts(); dials != 3 || closes != 3 {
		t.Errorf("%d sessions dialed and %d closed, want 3 and 3", dials, closes)
	}
}

// A stop during an outage logs the stopped pass with its unfinished files,
// exits 0 even with --once, and leaves no temporary file or open session.
func TestSyncStopWhileReconnecting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := time.Now().Add(-time.Hour)
		dev := newDevice()
		dev.set("MyWorks/a.fit", "abc", old)
		dev.set("MyWorks/b.fit", "abc", old)
		dev.set("MyWorks/c.fit", "abc", old)
		dev.faults = map[string]remote.Fault{"MyWorks/b.fit": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
		dev.use(t)
		connected := dial
		dial = func(ctx context.Context, endpoint string, log *slog.Logger) (remote.Session, error) {
			if n, _ := dev.counts(); n > 0 {
				return nil, &protocol.TransportError{Err: io.EOF}
			}
			return connected(ctx, endpoint, log)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Hour, cancel)
		dest := t.TempDir()
		var stderr strings.Builder
		code := run(ctx, []string{"sync", "--endpoint", "h:445", "--dest", dest, "--history-dir", t.TempDir(), "--once", "--workers", "1"}, io.Discard, &stderr)
		if code != exitOK {
			t.Errorf("exit %d after a stop, want 0", code)
		}
		if out := stderr.String(); !strings.Contains(out, `level=INFO msg="pass stopped" copied=1 replaced=0 adopted=0 waiting=0 failed=0 unfinished=2 skipped=0 unmatched=0 bytes=3 elapsed=1h0m0s `) || strings.Contains(out, "level=ERROR") {
			t.Errorf("log: want the stopped pass, got\n%s", out)
		}
		checkNoTemp(t, dest)
		if dials, closes := dev.counts(); dials != 1 || closes != 1 {
			t.Errorf("%d sessions dialed and %d closed, want 1 and 1", dials, closes)
		}
	})
}

// A pass that scans before every connect logs once, not at every try, that
// the telescope answers a scan but doesn't connect.
func TestReconnectScansLogOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		dev := newDevice()
		dev.set("MyWorks/a.fit", "abc", start.Add(-time.Hour))
		dev.use(t)
		connected := dial
		dial = func(ctx context.Context, endpoint string, log *slog.Logger) (remote.Session, error) {
			n, _ := dev.counts()
			if n > 0 && time.Since(start) < 10*time.Minute {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
			}
			dev.faults = nil
			if n == 0 {
				dev.faults = map[string]remote.Fault{"MyWorks/a.fit": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
			}
			return connected(ctx, endpoint, log)
		}
		useLAN(t, &lanNet{answers: map[netip.Addr][3]string{netip.MustParseAddr("192.0.2.20"): {"SERIAL-A", "S50_A", "Seestar S50"}}})
		useProfile(t, Saved{Endpoint: "192.0.2.20:445", LANSerial: "SERIAL-A", LANScan: "connect", Dest: t.TempDir(), HistoryDir: t.TempDir()})
		code, _, stderr := invoke(t, "sync", "--profile", "default", "--once")
		if code != exitOK || !strings.Contains(stderr, "msg=reconnected ") {
			t.Fatalf("exit %d, want 0 after a reconnect:\n%s", code, stderr)
		}
		if n := strings.Count(stderr, "didn't connect where it answered"); n != 1 {
			t.Errorf("%d lines that it didn't connect, want 1:\n%s", n, stderr)
		}
	})
}

// A pass ends when the telescope, where a scan found it, refuses the
// sign-in on 445, though 4445 then hangs or doesn't connect.
func TestReconnectRefusedWhereFound(t *testing.T) {
	for _, mode := range []string{"start", "connect"} {
		for _, hang := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/hang=%v", mode, hang), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					start := time.Now()
					dev := newDevice()
					dev.set("MyWorks/a.fit", "abc", start.Add(-time.Hour))
					dev.faults = map[string]remote.Fault{"MyWorks/a.fit": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
					dev.use(t)
					connected := dial
					dial = func(ctx context.Context, endpoint string, log *slog.Logger) (remote.Session, error) {
						switch n, _ := dev.counts(); {
						case n == 0:
							return connected(ctx, endpoint, log)
						case time.Since(start) > time.Hour:
							return nil, errors.New("the pass goes on")
						case endpoint == "192.0.2.20:445":
							return nil, &protocol.ResponseError{Code: 0xC000006D} // STATUS_LOGON_FAILURE
						case hang:
							<-ctx.Done()
							return nil, ctx.Err()
						}
						return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
					}
					useLAN(t, &lanNet{answers: map[netip.Addr][3]string{netip.MustParseAddr("192.0.2.20"): {"SERIAL-A", "S50_A", "Seestar S50"}}})
					useProfile(t, Saved{Endpoint: "192.0.2.20:445", LANSerial: "SERIAL-A", LANScan: mode, Dest: t.TempDir(), HistoryDir: t.TempDir()})
					ctx, cancel := context.WithTimeout(t.Context(), 2*time.Hour)
					defer cancel()
					var stderr strings.Builder
					code := run(ctx, []string{"sync", "--profile", "default", "--once", "--workers", "1"}, io.Discard, &stderr)
					if code != exitFailure || time.Since(start) > 2*time.Minute || !strings.Contains(stderr.String(), `msg="pass failed"`) {
						t.Errorf("exit %d after %v, want the pass failed at the first refusal:\n%s", code, time.Since(start), stderr.String())
					}
				})
			})
		}
	}
}

// A refusal by another telescope that took the address the pass copied
// from doesn't end the pass, which goes on once the scan finds its own.
func TestReconnectRefusedByAnother(t *testing.T) {
	for _, mode := range []string{"start", "connect"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dev := newDevice()
				dev.set("MyWorks/a.fit", "abc", time.Now().Add(-time.Hour))
				dev.faults = map[string]remote.Fault{"MyWorks/a.fit": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
				dev.use(t)
				n := &lanNet{answers: map[netip.Addr][3]string{netip.MustParseAddr("192.0.2.20"): {"SERIAL-A", "S50_A", "Seestar S50"}}}
				useLAN(t, n)
				connected := dial
				dial = func(ctx context.Context, endpoint string, log *slog.Logger) (remote.Session, error) {
					dials, _ := dev.counts()
					if dials > 0 && endpoint != "192.0.2.30:445" {
						return nil, &protocol.ResponseError{Code: 0xC000006D} // STATUS_LOGON_FAILURE
					}
					if dials > 0 {
						dev.faults = nil
					} else {
						n.mu.Lock()
						n.answers = map[netip.Addr][3]string{netip.MustParseAddr("192.0.2.20"): {"SERIAL-B", "Other", "Seestar S30"}}
						n.mu.Unlock()
						time.AfterFunc(10*time.Minute, func() {
							n.mu.Lock()
							defer n.mu.Unlock()
							n.answers = map[netip.Addr][3]string{
								netip.MustParseAddr("192.0.2.20"): {"SERIAL-B", "Other", "Seestar S30"},
								netip.MustParseAddr("192.0.2.30"): {"SERIAL-A", "S50_A", "Seestar S50"},
							}
						})
					}
					return connected(ctx, endpoint, log)
				}
				useProfile(t, Saved{Endpoint: "192.0.2.20:445", LANSerial: "SERIAL-A", LANScan: mode, Dest: t.TempDir(), HistoryDir: t.TempDir()})
				code, _, stderr := invoke(t, "sync", "--profile", "default", "--once", "--workers", "1")
				if code != exitOK || !strings.Contains(stderr, "msg=reconnected ") {
					t.Fatalf("exit %d, want 0 after a reconnect:\n%s", code, stderr)
				}
			})
		})
	}
}
