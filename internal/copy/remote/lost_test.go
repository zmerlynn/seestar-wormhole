package remote

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/hirochachacha/go-smb2/v2/x/protocol"
)

// Lost is true for a broken, timed-out or closed connection and for a
// session or share the server ended, however wrapped, and false for the
// failure of one file.
func TestLost(t *testing.T) {
	timeout := &protocol.TransportError{Err: &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ETIMEDOUT)}}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{timeout, true},
		{fmt.Errorf("download: %w", timeout), true},
		{&protocol.TransportError{Err: io.EOF}, true},
		{&net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed}, true},
		{&protocol.ResponseError{Code: statusNetworkNameDeleted}, true},
		{&protocol.ResponseError{Code: statusUserSessionDeleted}, true},
		{&fs.PathError{Op: "open", Path: "a.fit", Err: &protocol.ResponseError{Code: statusNetworkSessionExpired}}, true},
		{&protocol.ResponseError{Code: 0xC0000034}, false}, // STATUS_OBJECT_NAME_NOT_FOUND
		{&protocol.ResponseError{Code: 0xC0000022}, false}, // STATUS_ACCESS_DENIED
		{&fs.PathError{Op: "open", Path: "a.fit", Err: fs.ErrNotExist}, false},
		{io.ErrUnexpectedEOF, false},
		{errors.New("short file"), false},
		{nil, false},
	} {
		if got := Lost(tc.err); got != tc.want {
			t.Errorf("Lost(%v): got %v, want %v", tc.err, got, tc.want)
		}
	}
}

// Refused is true only for a server's refusal of the sign-in or access,
// however wrapped: an outage, a share a starting telescope doesn't have
// yet, and a local permission error may all pass.
func TestRefused(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errors.Join(errors.New("dial h:445"), &protocol.ResponseError{Code: statusLogonFailure}), true},
		{fmt.Errorf("mount: %w", &fs.PathError{Op: "mount", Path: "EMMC Images", Err: &protocol.ResponseError{Code: statusAccessDenied}}), true},
		{&protocol.ResponseError{Code: statusAccountDisabled}, true},
		{&protocol.ResponseError{Code: 0xC00000CC}, false}, // STATUS_BAD_NETWORK_NAME: no such share
		{&protocol.ResponseError{Code: statusUserSessionDeleted}, false},
		{&protocol.ResponseError{Code: 0xC000009A}, false}, // STATUS_INSUFFICIENT_RESOURCES
		{&protocol.TransportError{Err: io.EOF}, false},
		{&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, false},
		{&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EACCES)}, false},
		{&net.DNSError{Err: "no such host", Name: "h", IsNotFound: true}, false},
		{errors.New("unclear"), false},
		{nil, false},
	} {
		if got := Refused(tc.err); got != tc.want {
			t.Errorf("Refused(%v): got %v, want %v", tc.err, got, tc.want)
		}
	}
}
