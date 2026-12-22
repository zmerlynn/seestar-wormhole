package landiscovery

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hirochachacha/go-smb2/v2/x/protocol"

	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
)

// A connect that fails where the telescope answered and refused the
// sign-in says so to remote.Refused, whichever dial failed last. The
// refusal of an address another telescope answered from, or of a proxy's
// own computer on 445, doesn't count. The error's text and class stay
// those of the dial that got further, or of the time running out.
func TestFollowRefused(t *testing.T) {
	const saved, other = "192.0.2.20", "192.0.2.30"
	denied := &protocol.ResponseError{Code: 0xC000006D} // STATUS_LOGON_FAILURE
	unreachable := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	hang := errors.New("hangs until the time runs out")
	for _, c := range []struct {
		name     string
		endpoint string
		from     []string         // where SERIAL-A answers
		dials    map[string]error // other endpoints are unreachable
		// taken, when set, is an address SERIAL-B answers from once
		// takenAt is dialed.
		taken, takenAt string
		refused        bool
		text           string
	}{
		{"4445 hangs", saved + ":445", []string{saved}, map[string]error{saved + ":445": denied, saved + ":4445": hang}, "", "", true,
			"connect to the telescope: no answer after 30s"},
		{"4445 is unreachable", saved + ":445", []string{saved}, map[string]error{saved + ":445": denied}, "", "", true, saved + ":445: "},
		{"4445 refuses, 445 is unreachable", saved + ":445", []string{saved}, map[string]error{saved + ":4445": denied}, "", "", true, saved + ":445: "},
		{"another address fails after it", saved + ":445", []string{saved, other}, map[string]error{saved + ":445": denied}, "", "", true, other + ":445: "},
		{"another address hangs after it", saved + ":445", []string{saved, other}, map[string]error{saved + ":445": denied, other + ":445": hang}, "", "", true,
			"connect to the telescope: no answer after 30s"},
		{"no refusal", saved + ":445", []string{saved}, nil, "", "", false, saved + ":445: "},
		{"another telescope answers during the dial", saved + ":445", []string{saved}, map[string]error{saved + ":445": denied}, saved, saved + ":445", false, denied.Error()},
		{"another telescope answers after the dial", saved + ":445", []string{saved}, map[string]error{saved + ":445": denied, saved + ":4445": hang}, saved, saved + ":4445", false,
			"connect to the telescope: no answer after 30s"},
		{"the proxy's computer on 445", saved + ":4445", []string{saved}, map[string]error{saved + ":445": denied}, "", "", false, saved + ":445: "},
		{"through the proxy", saved + ":4445", []string{saved}, map[string]error{saved + ":445": denied, saved + ":4445": denied}, "", "", true, saved + ":445: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var replies []datagram
				for _, a := range c.from {
					replies = append(replies, answer("SERIAL-A", a))
				}
				// The scan outlasts the budget only where a dial hangs.
				s, conn := observedScan(20*time.Second, replies...)
				_, r, _, err := Follow(t.Context(), s, c.endpoint, "SERIAL-A", func(ctx context.Context, ep string) (*session, error) {
					if ep == c.takenAt {
						conn.deliver(t, answer("SERIAL-B", c.taken))
					}
					switch err := c.dials[ep]; err {
					case hang:
						<-ctx.Done()
						return nil, ctx.Err()
					case nil:
						return nil, unreachable
					default:
						return nil, err
					}
				}, release)
				if err == nil || !strings.Contains(err.Error(), c.text) || r.NotSeen {
					t.Fatalf("got %+v %v, want an error with %q", r, err, c.text)
				}
				if got := remote.Refused(err); got != c.refused {
					t.Errorf("Refused(%v): got %v, want %v", err, got, c.refused)
				}
				if timedOut := strings.Contains(c.text, "no answer"); errors.Is(err, context.DeadlineExceeded) != timedOut {
					t.Errorf("%v: a timeout is %v, want %v", err, !timedOut, timedOut)
				}
			})
		})
	}
}

// A saved address where only another telescope answers isn't dialed, so
// that one can't refuse in the saved one's place.
func TestFollowRefusedByAnother(t *testing.T) {
	s, _ := observedScan(100*time.Millisecond, answer("SERIAL-B", "192.0.2.20"))
	_, _, _, err := Follow(t.Context(), s, "192.0.2.20:445", "SERIAL-A", func(context.Context, string) (*session, error) {
		t.Error("dialed")
		return nil, &protocol.ResponseError{Code: 0xC000006D}
	}, release)
	if !otherAt(err, "192.0.2.20", "SERIAL-B") || remote.Refused(err) {
		t.Fatal(err)
	}
}
