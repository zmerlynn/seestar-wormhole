package edge

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/pion/transport/v5/deadline"
	profile "github.com/zmerlynn/seestar-wormhole/internal/dtls"
)

// ErrDTLSQueueFull reports bounded receive saturation. The packet transport may
// discard this datagram as loss; it must not terminate an established session.
var ErrDTLSQueueFull = errors.New("dtls: packet queue full")

// ErrDTLSBudget means lifetime control traffic exhausted the local storage budget.
var ErrDTLSBudget = errors.New("dtls: control traffic budget exhausted")

// DTLSReceivePackets is the inbound queue depth. A bulk download arrives at
// about 2,300 datagrams/s, and the Pion reader stalls whenever the session owner
// falls behind; 512 slots cover about 220 ms. With the 32-slot outbound queue
// this stays inside the DTLS layer's 1024-object, 8 MiB session reservation.
const DTLSReceivePackets = 512

// DTLSPackets connects Pion to IOTC datatype-1 datagrams without a UDP socket.
// The owner calls Deliver and drains Outgoing. The receive queue holds at most
// 512*1388 bytes (694 KiB), the send queue 32*1388. There is one Pion reader/writer. Close unblocks reads and is idempotent.
// The mutex protects closure, application admission and control accounting; never held over I/O.
type DTLSPackets struct {
	// Logger is installed by the owner before starting workers.
	Logger   *slog.Logger
	discards [3]uint64 // R027, R028, R131; protected by mu

	mu                          sync.Mutex
	writeMu                     sync.Mutex
	receipts                    chan error
	closed                      bool
	applicationReady            bool
	controlBytes, controlCount  int
	mtu                         int
	rx, tx                      chan []byte
	done                        chan struct{}
	readDeadline, writeDeadline *deadline.Deadline
}

// NewDTLSPackets constructs a bounded packet path. MTU includes DTLS record
// overhead but excludes the IOTC envelope. 256 is a local minimum, 1388 the BIO cap.
func NewDTLSPackets(mtu int) (*DTLSPackets, error) {
	if mtu < 256 || mtu > profile.MaxDatagram {
		return nil, errors.New("dtls: invalid MTU")
	}
	return &DTLSPackets{mtu: mtu, rx: make(chan []byte, DTLSReceivePackets), tx: make(chan []byte, 32), done: make(chan struct{}), readDeadline: deadline.New(), writeDeadline: deadline.New()}, nil
}

// Deliver copies one complete IOTC payload. The caller must fail the attempt on
// error. Before authenticated handshake completion, application records are
// discarded, including those coalesced with control records (RFC 6347 section 4.2.4).
// Datatype 0 is simple data and is always rejected.
// Feed one IOTC payload as a datagram; simple data cannot bypass DTLS:
// https://github.com/zmerlynn/seestar-spec/blob/v1/spec/transport/iotc/dtls.md#encapsulation-and-role
// https://github.com/zmerlynn/seestar-spec/blob/v1/spec/transport/rdt/session.md#secure-channel
func (p *DTLSPackets) Deliver(datatype byte, b []byte) (result error) {
	if datatype != 1 {
		return errors.New("dtls: plaintext or unsupported datatype")
	}
	control, n, err := profile.DecodeDatagram(b)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return net.ErrClosed
	}
	// Pion bounds fragment and transcript caches. This adapter also bounds
	// all lifetime control input, including post-handshake messages, before it
	// enters the library. Policy permits ample retransmissions of this PSK profile.
	if n > 0 && (p.controlCount >= 512 || n > 256*1024-p.controlBytes) {
		return ErrDTLSBudget
	}
	// Local policy drops application records until authenticated readiness,
	// preserving every control record in order with the Pion decode used above.
	// The queued payload is owned; never edit or retain the caller's buffer.
	var owned []byte
	if !p.applicationReady && n != len(b) {
		p.discards[0]++
		if n == 0 {
			return nil
		}
		owned = make([]byte, 0, n)
		for _, record := range control {
			owned = append(owned, record...)
		}
	} else {
		owned = bytes.Clone(b)
	}
	select {
	case p.rx <- owned:
		if n > 0 {
			p.controlBytes += n
			p.controlCount++
		}
		return nil
	default:
		p.discards[1]++
		return ErrDTLSQueueFull
	}
}

// allowApplication is called only after the library authenticates the handshake.
func (p *DTLSPackets) allowApplication() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.applicationReady = true
}

// Outgoing transfers owned payloads to IOTC; send each with datatype 1, partial
// encryption enabled, and its existing session/channel identity. Never concatenate.
// This channel is not closed; use Done to terminate the owner pump.
func (p *DTLSPackets) Outgoing() <-chan []byte { return p.tx }

// Done closes when the adapter is closed.
func (p *DTLSPackets) Done() <-chan struct{} { return p.done }
func (p *DTLSPackets) ReadFrom(b []byte) (n int, addr net.Addr, result error) {
	select {
	case <-p.done:
		return 0, nil, net.ErrClosed
	case <-p.readDeadline.Done():
		return 0, nil, os.ErrDeadlineExceeded
	default:
	}
	select {
	case <-p.done:
		return 0, nil, net.ErrClosed
	case <-p.readDeadline.Done():
		return 0, nil, os.ErrDeadlineExceeded
	case d := <-p.rx:
		if len(b) < len(d) {
			p.mu.Lock()
			p.discards[2]++
			p.mu.Unlock()
			return 0, nil, io.ErrShortBuffer
		}
		return copy(b, d), dtlsAddr{}, nil
	}
}
func (p *DTLSPackets) WriteTo(b []byte, _ net.Addr) (n int, result error) {
	if len(b) == 0 || len(b) > p.mtu {
		return 0, errors.New("dtls: packet exceeds MTU")
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	select {
	case <-p.done:
		return 0, net.ErrClosed
	case <-p.writeDeadline.Done():
		return 0, os.ErrDeadlineExceeded
	default:
	}
	select {
	case p.tx <- bytes.Clone(b):
	case <-p.done:
		return 0, net.ErrClosed
	case <-p.writeDeadline.Done():
		return 0, os.ErrDeadlineExceeded
	}
	if p.receipts != nil {
		select {
		case err := <-p.receipts:
			if err != nil {
				return 0, err
			}
		case <-p.done:
			return 0, net.ErrClosed
		}
	}
	return len(b), nil
}

// EnableWriteCompletion makes each write wait for the IOTC socket completion.
// Configure before starting Pion. CompleteWrite is called by the nonblocking owner.
func (p *DTLSPackets) EnableWriteCompletion() { p.receipts = make(chan error, 1) }
func (p *DTLSPackets) CompleteWrite(err error) {
	select {
	case p.receipts <- err:
	default:
	}
}

func (p *DTLSPackets) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		close(p.done)
		p.readDeadline.Set(time.Time{})
		p.writeDeadline.Set(time.Time{})
		// Queues remain bounded until the owner releases this adapter. Draining
		// here would race an active consumer and could block shutdown.
	}
	return nil
}
func (*DTLSPackets) LocalAddr() net.Addr                  { return dtlsAddr{} }
func (p *DTLSPackets) SetDeadline(t time.Time) error      { return p.setDeadlines(t, true, true) }
func (p *DTLSPackets) SetReadDeadline(t time.Time) error  { return p.setDeadlines(t, true, false) }
func (p *DTLSPackets) SetWriteDeadline(t time.Time) error { return p.setDeadlines(t, false, true) }
func (p *DTLSPackets) setDeadlines(t time.Time, read, write bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return net.ErrClosed
	}
	if read {
		p.readDeadline.Set(t)
	}
	if write {
		p.writeDeadline.Set(t)
	}
	return nil
}

type dtlsAddr struct{}

func (dtlsAddr) Network() string { return "iotc" }
func (dtlsAddr) String() string  { return "iotc-dtls" }

// Discards returns cumulative datagram-loss counters for R027, R028 and R131.
func (p *DTLSPackets) Discards() [3]uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.discards
}
