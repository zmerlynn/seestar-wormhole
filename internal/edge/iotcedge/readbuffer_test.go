package iotcedge

import (
	"bytes"
	"log/slog"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
)

type refusingConn struct {
	*net.UDPConn
	requested int
}

func (c *refusingConn) SetReadBuffer(n int) error {
	c.requested = n
	return syscall.ENOBUFS
}

func TestReadBufferRequested(t *testing.T) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	var logs bytes.Buffer
	var once sync.Once
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	requestReadBuffer(udp, logger, &once)
	requestReadBuffer(udp, logger, &once)
	if strings.Count(logs.String(), `"msg":"iotc_read_buffer"`) != 1 || !strings.Contains(logs.String(), `"level":"INFO"`) ||
		!strings.Contains(logs.String(), `"requested":4194304`) || strings.Contains(logs.String(), `"granted":-1`) {
		t.Fatalf("log = %s", &logs)
	}
	t.Log(strings.TrimSpace(logs.String()))
}

// A refused request is a warning; the socket still receives.
func TestReadBufferRefusalIsNotFatal(t *testing.T) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	var logs bytes.Buffer
	c := &refusingConn{UDPConn: udp}
	requestReadBuffer(c, slog.New(slog.NewJSONHandler(&logs, nil)), &sync.Once{})
	if c.requested != ReadBuffer {
		t.Fatalf("requested %d, want %d", c.requested, ReadBuffer)
	}
	if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), `"error":"`+syscall.ENOBUFS.Error()+`"`) {
		t.Fatalf("log = %s", &logs)
	}
	if _, err := udp.WriteToUDP([]byte{1}, udp.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	if n, _, err := udp.ReadFromUDP(make([]byte, 2)); n != 1 || err != nil {
		t.Fatal(n, err)
	}
}

// Success is logged once per process, but every refusal warns: a later
// attempt that falls back to the default buffer is never silent.
func TestReadBufferRefusalAfterSuccessWarns(t *testing.T) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	var logs bytes.Buffer
	var once sync.Once
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	requestReadBuffer(udp, logger, &once)
	requestReadBuffer(&refusingConn{UDPConn: udp}, logger, &once)
	requestReadBuffer(&refusingConn{UDPConn: udp}, logger, &once)
	requestReadBuffer(udp, logger, &once)
	if strings.Count(logs.String(), `"level":"INFO"`) != 1 || strings.Count(logs.String(), `"level":"WARN"`) != 2 {
		t.Fatalf("log = %s", &logs)
	}
}
