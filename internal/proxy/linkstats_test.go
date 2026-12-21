package proxy

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/core"
	"github.com/zmerlynn/seestar-wormhole/internal/p2ptunnel"
	"github.com/zmerlynn/seestar-wormhole/internal/rdt"
)

func TestLinkSummary(t *testing.T) {
	var logs bytes.Buffer
	work := make(chan func(core.Instant), 4)
	work <- nil
	work <- nil
	x := &stack{f: &factory{s: &Session{logger: slog.New(slog.NewJSONHandler(&logs, nil)), work: work}}, secureTX: make(chan []byte, 16)}
	x.initDiscardSummary(0)
	x.reliable, _ = rdt.New(runtimeRDTConfig())
	x.reliable.Step(rdt.Event{Kind: rdt.Start}, 0)
	x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: rdt.Packet{Type: rdt.Heartbeat, Version: 5, ID: 9}}, 0)
	x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: rdt.Packet{Type: rdt.HeartbeatACK, Version: 5, ID: 1}}, 0)
	if x.reliable.Status() != rdt.Established {
		t.Fatal("rdt not established")
	}
	x.discardSummary(core.Instant(discardInterval))
	if logs.Len() != 0 {
		t.Fatalf("idle interval logged: %s", &logs)
	}
	for _, p := range []rdt.Packet{
		{Type: rdt.Data, Version: 5, ID: 1, Transmissions: 1, Payload: []byte("a")},
		{Type: rdt.Data, Version: 5, ID: 1, Sequence: rdt.Sequence{Low: 2}, Transmissions: 2, Payload: []byte("c")},
	} {
		x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: p}, 0)
	}
	x.channels[3] = &stream{port: 445, rx: make(chan delivery, 1)}
	x.applyTunnelAction(p2ptunnel.Action{Kind: p2ptunnel.WriteLocal, Channel: 3, Data: make([]byte, 1000)}, nil)
	x.linkBytes(3, 1, 10)
	x.linkWork()
	x.now = core.Instant(time.Millisecond)
	x.rdtAction(rdt.Action{Kind: rdt.Send, Data: []byte{1}})
	x.linkSendComplete(core.Instant(3 * time.Millisecond))
	x.discardSummary(core.Instant(2 * discardInterval))
	line := logs.String()
	for _, want := range []string{
		`"level":"INFO","msg":"transport_link_summary"`,
		`"data_in_order":1,"data_gap_open":1,"data_gap_fill":0`,
		`"reorder_1":0,"reorder_2_8":0,"reorder_9_64":0,"reorder_65_up":0`,
		`"data_tx_1":1,"data_tx_2":1,"data_tx_3_up":0`,
		`"dup_in_rx":0,"dup_below_read":0`,
		`"ack2_sent":1,"sack2_sent":0,"ack2_duplicate":0,"ack_fallback":0`, // the gap flushes the pending ACK2
		`"ack_delay_p50_ms":0,"ack_delay_p99_ms":0,"ack_delay_max_ms":0`,
		`"send_done_max_ms":2`,
		`"controls_deferred":0,"ack_merge_lost":0`,
		`"work_queue_peak":2,"secure_tx_peak":1`,
		`"rto_ms":500,"device_in_flight":2`,
		`"port_445_rx_bytes":1000,"port_445_tx_bytes":10`,
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("summary lacks %s: %s", want, line)
		}
	}
	if strings.Count(line, "transport_link_summary") != 1 || strings.Contains(line, "transport_discard_summary") {
		t.Fatalf("summary count: %s", line)
	}
	logs.Reset()
	x.discardSummary(core.Instant(3 * discardInterval))
	if logs.Len() != 0 {
		t.Fatalf("idle interval after traffic logged: %s", &logs)
	}
}

func TestLinkSendRing(t *testing.T) {
	x := &stack{secureTX: make(chan []byte, 16)}
	x.linkSendComplete(5) // no outstanding Send
	for i := range 40 {
		x.linkSend(core.Instant(i))
	}
	if x.link.sendLen != len(x.link.sendAt) {
		t.Fatalf("ring len %d", x.link.sendLen)
	}
	for range 40 {
		x.linkSendComplete(core.Instant(100))
	}
	if x.link.sendLen != 0 || x.link.sendDone.Count() != len(x.link.sendAt) || x.link.sendDone.Max() != 100 {
		t.Fatalf("ring len=%d samples=%d max=%v", x.link.sendLen, x.link.sendDone.Count(), x.link.sendDone.Max())
	}
}

func TestLinkSummaryTrailingInterval(t *testing.T) {
	var logs bytes.Buffer
	x := &stack{f: &factory{s: &Session{logger: slog.New(slog.NewJSONHandler(&logs, nil))}}, secureTX: make(chan []byte, 16)}
	x.initDiscardSummary(0)
	x.reliable, _ = rdt.New(runtimeRDTConfig())
	x.reliable.Step(rdt.Event{Kind: rdt.Start}, 0)
	x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: rdt.Packet{Type: rdt.Heartbeat, Version: 5, ID: 9}}, 0)
	x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: rdt.Packet{Type: rdt.HeartbeatACK, Version: 5, ID: 1}}, 0)
	at := func(d time.Duration) core.Instant { return core.Instant(discardInterval + d) }
	// The first DATA is ACKed at once; the second, inside 3ms, just before the
	// tick, waits for the fallback ACK, and its SendComplete lands after the tick.
	x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: rdt.Packet{Type: rdt.Data, Version: 5, ID: 1, Transmissions: 1, Payload: []byte("a")}}, at(-2*time.Millisecond))
	x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: rdt.Packet{Type: rdt.Data, Version: 5, ID: 1, Sequence: rdt.Sequence{Low: 1}, Transmissions: 1, Payload: []byte("b")}}, at(-time.Millisecond))
	x.discardSummary(at(0))
	if !strings.Contains(logs.String(), `"data_in_order":2`) {
		t.Fatalf("traffic interval: %s", &logs)
	}
	logs.Reset()
	for _, a := range x.reliable.Step(rdt.Event{Kind: rdt.Tick}, at(99*time.Millisecond)) {
		x.now = at(99 * time.Millisecond)
		x.rdtAction(a)
	}
	x.linkSendComplete(at(101 * time.Millisecond))
	x.discardSummary(at(discardInterval))
	if line := logs.String(); !strings.Contains(line, `"ack2_sent":1,"sack2_sent":0,"ack2_duplicate":0,"ack_fallback":1`) || !strings.Contains(line, `"ack_delay_max_ms":100`) || !strings.Contains(line, `"send_done_max_ms":2`) {
		t.Fatalf("trailing ACK interval: %s", line)
	}
	logs.Reset()
	// A completion left over from an emitting interval still reports once.
	x.linkSend(at(discardInterval + time.Second))
	x.linkSendComplete(at(discardInterval + time.Second + time.Millisecond))
	x.discardSummary(at(2 * discardInterval))
	if line := logs.String(); !strings.Contains(line, `"data_in_order":0`) || !strings.Contains(line, `"send_done_max_ms":1`) {
		t.Fatalf("trailing completion interval: %s", line)
	}
	logs.Reset()
	// Heartbeat sends alone stay silent afterward.
	x.linkSend(at(2*discardInterval + time.Second))
	x.linkSendComplete(at(2*discardInterval + time.Second + time.Millisecond))
	x.discardSummary(at(3 * discardInterval))
	if logs.Len() != 0 {
		t.Fatalf("heartbeat-only interval logged: %s", &logs)
	}
	// Release flushes pending counters.
	x.reliable.Step(rdt.Event{Kind: rdt.Receive, Packet: rdt.Packet{Type: rdt.Data, Version: 5, ID: 1, Sequence: rdt.Sequence{Low: 2}, Transmissions: 1, Payload: []byte("c")}}, at(3*discardInterval+time.Second))
	x.flushDiscardSummary()
	if !strings.Contains(logs.String(), `"data_in_order":1`) {
		t.Fatalf("release flush: %s", &logs)
	}
}

func TestLinkBytesStaleLocalData(t *testing.T) {
	x := &stack{}
	old := &stream{port: 445, ready: make(chan p2ptunnel.Action, 1)}
	x.channels[3] = old
	x.applyTunnelAction(p2ptunnel.Action{Kind: p2ptunnel.ReadLocal, Channel: 3, Generation: 1, Token: 5}, nil)
	// The channel is reused before the old stream's read arrives.
	x.channels[3] = &stream{port: 80, ready: make(chan p2ptunnel.Action, 1)}
	x.applyTunnelAction(p2ptunnel.Action{Kind: p2ptunnel.ReadLocal, Channel: 3, Generation: 2, Token: 6}, nil)
	x.linkLocalData(p2ptunnel.Event{Kind: p2ptunnel.LocalData, Channel: 3, Generation: 1, Token: 5, Data: make([]byte, 100)})
	x.linkLocalData(p2ptunnel.Event{Kind: p2ptunnel.LocalData, Channel: 3, Generation: 2, Token: 6, Data: make([]byte, 7)})
	x.linkLocalData(p2ptunnel.Event{Kind: p2ptunnel.LocalData, Channel: 3, Generation: 2, Token: 6, Data: make([]byte, 9)}) // repeat token
	if b := x.link.ports[80]; b == nil || b[1] != 7 || x.link.ports[445] != nil {
		t.Fatalf("ports %v", x.link.ports)
	}
}
