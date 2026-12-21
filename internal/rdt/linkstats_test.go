package rdt

import (
	"testing"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/core"
)

func dataTx(s uint32, tx byte) Event {
	e := incoming(Data, s, "x")
	e.Packet.Transmissions = tx
	return e
}

func TestLinkStatsArrival(t *testing.T) {
	m := newMachine(t, nil)
	ready(t, m)
	for _, e := range []Event{
		dataTx(0, 1), dataTx(1, 1), // in order
		dataTx(3, 1),               // opens a gap
		dataTx(4, 1),               // in order after the highest
		dataTx(2, 1),               // fills, 2 below the highest
		dataTx(6, 1), dataTx(5, 2), // a resend fill is not reordering
		dataTx(3, 2), // held in rx
	} {
		m.Step(e, 0)
	}
	m.Step(Event{Kind: Read, Count: 8196}, 0)
	for _, e := range []Event{
		dataTx(0, 3), // below nextRead
		dataTx(7, 1),
		dataTx(9, 1), dataTx(8, 1), // distance 1
		dataTx(30, 1), dataTx(10, 1), // distance 20
		dataTx(200, 1), dataTx(11, 1), // distance 189
		dataTx(201, 0), // wrapped tx_count
	} {
		m.Step(e, 0)
	}
	got := m.TakeLinkStats()
	if got.InOrder != 5 || got.GapOpen != 5 || got.GapFill != 5 {
		t.Fatalf("order %d/%d/%d", got.InOrder, got.GapOpen, got.GapFill)
	}
	if got.Reorder != [4]uint64{1, 1, 1, 1} {
		t.Fatalf("reorder %v", got.Reorder)
	}
	if got.Transmissions != [3]uint64{13, 2, 2} {
		t.Fatalf("transmissions %v", got.Transmissions)
	}
	if got.DuplicateHeld != 1 || got.DuplicateRead != 1 || m.Discards()[6] != 2 {
		t.Fatalf("duplicates %d/%d R093=%d", got.DuplicateHeld, got.DuplicateRead, m.Discards()[6])
	}
	// lastContiguous is 11; the highest seen is 201.
	if got.InFlight != 190 {
		t.Fatalf("in flight %d", got.InFlight)
	}
	if next := m.TakeLinkStats(); next.InOrder != 0 || next.Transmissions != [3]uint64{} || next.InFlight != 190 || next.RTO != m.RTO() {
		t.Fatalf("interval not reset or gauges lost: %+v", next)
	}
}

func TestLinkStatsCapacityRefusalIsNotArrival(t *testing.T) {
	m := newMachine(t, func(c *Config) { c.RXBytes = 1 })
	ready(t, m)
	m.Step(incoming(Data, 0, "xx"), 0)
	got := m.TakeLinkStats()
	if m.Discards()[7] != 1 || got.Transmissions[0] != 1 || got.InOrder+got.GapOpen+got.GapFill != 0 || got.ACKDelay.Count() != 0 {
		t.Fatalf("refused packet classified: %+v", got)
	}
}

func TestLinkStatsACKs(t *testing.T) {
	m := newMachine(t, nil)
	ready(t, m)
	ms := func(n int) core.Instant { return core.Instant(time.Duration(n) * time.Millisecond) }
	step := func(e Event, at core.Instant) []Packet { return packets(t, m.Step(e, at)) }
	if p := step(incoming(Data, 0, "x"), 0); len(p) != 0 {
		t.Fatalf("ACK inside 3ms: %v", p)
	}
	if p := step(Event{Kind: Tick}, ms(100)); len(p) != 1 || p[0].Type != ACK2 {
		t.Fatalf("fallback ACK2: %v", p)
	}
	if p := step(incoming(Data, 1, "x"), ms(200)); len(p) != 1 || p[0].Type != ACK2 {
		t.Fatalf("immediate ACK2: %v", p)
	}
	if p := step(incoming(Data, 0, "x"), ms(201)); len(p) != 1 || p[0].Type != ACK2 {
		t.Fatalf("duplicate ACK2: %v", p)
	}
	if p := step(Event{Kind: Tick}, ms(301)); len(p) != 1 || p[0].Type != ACK2 {
		t.Fatalf("duplicate repeat: %v", p)
	}
	if p := step(incoming(Data, 3, "x"), ms(400)); len(p) != 0 {
		t.Fatalf("first SACK run packet sent: %v", p)
	}
	if p := step(Event{Kind: Tick}, ms(500)); len(p) != 1 || p[0].Type != SACK2 {
		t.Fatalf("fallback SACK2: %v", p)
	}
	got := m.TakeLinkStats()
	if got.ACK2 != 4 || got.SACK2 != 1 || got.DuplicateACK2 != 1 || got.FallbackACKs != 3 {
		t.Fatalf("ACKs %d/%d/%d/%d", got.ACK2, got.SACK2, got.DuplicateACK2, got.FallbackACKs)
	}
	// 100ms, 0, 0 and 100ms; the repeat answers no new DATA.
	if got.ACKDelay.Count() != 4 || got.ACKDelay.Max() != 100*time.Millisecond || got.ACKDelay.Quantile(0.5) != time.Microsecond {
		t.Fatalf("delay count=%d max=%v p50=%v", got.ACKDelay.Count(), got.ACKDelay.Max(), got.ACKDelay.Quantile(0.5))
	}
}

func TestLinkStatsDeferredControls(t *testing.T) {
	m := newMachine(t, func(c *Config) { c.SendCapacity = 1 })
	ready(t, m) // the HeartbeatACK holds the only send slot
	m.Step(incoming(Data, 0, "x"), core.Instant(10*time.Millisecond))
	m.Step(incoming(Data, 1, "x"), core.Instant(20*time.Millisecond))
	m.Step(incoming(Data, 1, "x"), core.Instant(21*time.Millisecond))
	if p := packets(t, m.Step(Event{Kind: SendComplete}, core.Instant(30*time.Millisecond))); len(p) != 1 || p[0].Type != ACK2 || p[0].Sequence.Low != 1 {
		t.Fatalf("deferred ACK2: %v", p)
	}
	got := m.TakeLinkStats()
	// Three ACK2 requests share one deferred slot; none loses information.
	if got.Deferred != 3 || got.LostMerges != 0 || got.ACK2 != 1 || got.ACKDelay.Max() != 20*time.Millisecond {
		t.Fatalf("deferred=%d lost=%d ack2=%d delay=%v", got.Deferred, got.LostMerges, got.ACK2, got.ACKDelay.Max())
	}
	m.cfg.SendCapacity, m.sends = 1, 1
	m.send(Packet{Type: DataACK})
	m.send(Packet{Type: DataACK, Sequence: Sequence{Low: 1}})
	if got := m.TakeLinkStats(); got.Deferred != 2 || got.LostMerges != 1 || m.Discards()[1] != 1 {
		t.Fatalf("lost merge deferred=%d lost=%d R088=%d", got.Deferred, got.LostMerges, m.Discards()[1])
	}
}

func TestLatencyHistogram(t *testing.T) {
	var l Latency
	if l.Quantile(0.5) != 0 || l.Max() != 0 {
		t.Fatal("empty histogram")
	}
	for i := 1; i <= 100; i++ {
		l.Add(time.Duration(i) * time.Millisecond)
	}
	l.Add(-time.Second)
	for _, tc := range []struct {
		q    float64
		want time.Duration
	}{{0.5, 50 * time.Millisecond}, {0.99, 99 * time.Millisecond}, {1, 100 * time.Millisecond}} {
		got := l.Quantile(tc.q)
		if got < tc.want || got > tc.want*5/4 || got > l.Max() {
			t.Fatalf("q%.2f = %v, want %v..+25%%", tc.q, got, tc.want)
		}
	}
	if l.Count() != 101 || l.Max() != 100*time.Millisecond || l.Quantile(0) != time.Microsecond {
		t.Fatalf("count=%d max=%v min=%v", l.Count(), l.Max(), l.Quantile(0))
	}
	l = Latency{}
	l.Add(time.Hour)
	if l.Quantile(0.5) != time.Hour {
		t.Fatalf("overflow bucket = %v", l.Quantile(0.5))
	}
}

func TestSpan(t *testing.T) {
	for _, tc := range []struct {
		a, b Sequence
		want uint64
	}{
		{Sequence{5, 0}, Sequence{5, 0}, 0},
		{Sequence{9, 0}, Sequence{5, 0}, 0},
		{Sequence{5, 0}, Sequence{9, 0}, 4},
		{Sequence{0xf0000000, 0}, Sequence{0, 1}, 1},
		{Sequence{0xefffffff, 3}, Sequence{2, 4}, 4},
		{Sequence{0, 0}, Sequence{0, 2}, 1<<64 - 1},
	} {
		if got := span(tc.a, tc.b); got != tc.want {
			t.Fatalf("span(%v, %v) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
