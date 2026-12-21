package cli

import (
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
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
