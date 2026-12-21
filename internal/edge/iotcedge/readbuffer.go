package iotcedge

import (
	"log/slog"
	"sync"
	"syscall"
)

// ReadBuffer is the IOTC UDP receive buffer requested from the kernel. A bulk
// download arrives at about 2,300 datagrams/s, so 4 MiB holds more than a
// second of them while the reader waits on the session owner. Linux caps the
// request at net.core.rmem_max and macOS at kern.ipc.maxsockbuf.
const ReadBuffer = 4 << 20

var readBufferLogged sync.Once

type readBufferConn interface {
	SetReadBuffer(int) error
	SyscallConn() (syscall.RawConn, error)
}

// requestReadBuffer asks for ReadBuffer and logs what the kernel granted, once
// per once. A refusal is logged and leaves the system default in place.
func requestReadBuffer(c readBufferConn, logger *slog.Logger, once *sync.Once) {
	err := c.SetReadBuffer(ReadBuffer)
	if logger == nil {
		return
	}
	once.Do(func() {
		granted := -1
		if rc, e := c.SyscallConn(); e == nil {
			rc.Control(func(fd uintptr) {
				if n, e := readBufferSize(fd); e == nil {
					granted = n
				}
			})
		}
		if err != nil {
			logger.Warn("iotc_read_buffer", "requested", ReadBuffer, "granted", granted, "error", err.Error())
			return
		}
		logger.Info("iotc_read_buffer", "requested", ReadBuffer, "granted", granted)
	})
}
