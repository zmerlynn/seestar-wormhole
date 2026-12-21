//go:build unix

package iotcedge

import "golang.org/x/sys/unix"

// readBufferSize reports SO_RCVBUF. Linux reports twice the stored request.
func readBufferSize(fd uintptr) (int, error) {
	return unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF)
}
