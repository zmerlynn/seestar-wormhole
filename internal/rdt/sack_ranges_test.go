package rdt

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/core"
	"github.com/zmerlynn/seestar-wormhole/internal/sim"
)

func sackRanges(t *testing.T, a []Action) [][]Range {
	t.Helper()
	var out [][]Range
	for _, p := range packets(t, a) {
		if p.Type == SACK2 {
			s, err := DecodeSACK(p.Payload)
			if err != nil || len(p.Payload) != SACKSize {
				t.Fatal(err, len(p.Payload))
			}
			out = append(out, s.Entries[:s.Count])
		}
	}
	return out
}
func seqRange(start, end uint32) Range { return Range{Sequence{Low: start}, Sequence{Low: end}} }

// Each SACK2 repeats the newest earlier ranges still above the contiguous point.
func TestSACKRepeatsRecentRanges(t *testing.T) {
	m := newMachine(t, nil)
	ready(t, m)
	at := func(ms int) core.Instant { return core.Instant(time.Duration(ms) * time.Millisecond) }
	m.Step(incoming(Data, 0, "a"), 0)
	var got [][]Range
	for i, s := range []uint32{2, 4, 6, 8, 10, 12, 14} {
		got = append(got, sackRanges(t, m.Step(incoming(Data, s, "x"), at(i+1)))...)
	}
	want := [][]Range{
		{seqRange(2, 2)},
		{seqRange(2, 2), seqRange(4, 4)},
		{seqRange(2, 2), seqRange(4, 4), seqRange(6, 6)},
		{seqRange(2, 2), seqRange(4, 4), seqRange(6, 6), seqRange(8, 8)},
		{seqRange(4, 4), seqRange(6, 6), seqRange(8, 8), seqRange(10, 10)},
		{seqRange(6, 6), seqRange(8, 8), seqRange(10, 10), seqRange(12, 12)},
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("ranges=%v", got)
	}
	// Ranges at or below the contiguous point are dropped. Filling 1, 3, 5 and
	// 7 makes 8 contiguous; the next SACK2 drops 8 and keeps 10 to 16.
	for i, s := range []uint32{1, 3, 5, 7} {
		m.Step(incoming(Data, s, "x"), at(20+5*i))
	}
	m.Step(incoming(Data, 16, "x"), at(40))
	var wire []byte
	for _, a := range m.Step(incoming(Data, 18, "x"), at(41)) {
		if a.Kind == Send && a.Data[4] == byte(SACK2) {
			wire = a.Data
		}
	}
	want2 := unhex(t, "5a97c2f145054800080000000000000001090000"+"0000000004000000"+
		"0a000000000000000a00000000000000"+"0c000000000000000c00000000000000"+
		"0e000000000000000e00000000000000"+"10000000000000001000000000000000")
	if m.lastContiguous.Low != 8 || !bytes.Equal(wire, want2) {
		t.Fatalf("SACK=%x contiguous=%v", wire, m.lastContiguous)
	}
}

// A run that touches an earlier range is reported as their union.
func TestSACKMergesTouchingRanges(t *testing.T) {
	m := newMachine(t, nil)
	ready(t, m)
	m.Step(incoming(Data, 0, "a"), 0)
	m.Step(incoming(Data, 2, "x"), 0)
	if got := sackRanges(t, m.Step(incoming(Data, 3, "x"), core.Instant(4*time.Millisecond))); len(got) != 1 || !slices.Equal(got[0], []Range{seqRange(2, 3)}) {
		t.Fatal(got)
	}
	m.Step(incoming(Data, 4, "x"), core.Instant(5*time.Millisecond))
	if got := sackRanges(t, m.Step(incoming(Data, 6, "x"), core.Instant(6*time.Millisecond))); len(got) != 1 || !slices.Equal(got[0], []Range{seqRange(2, 4)}) {
		t.Fatal(got)
	}
	// A duplicate inside a reported range overlaps it.
	m.Step(incoming(Data, 3, "x"), core.Instant(7*time.Millisecond))
	if got := sackRanges(t, m.Step(incoming(Data, 8, "x"), core.Instant(8*time.Millisecond))); len(got) != 1 || !slices.Equal(got[0], []Range{seqRange(2, 4), seqRange(6, 6)}) {
		t.Fatal(got)
	}
}

// Every reported range is held, above the contiguous point, ascending and
// disjoint, whatever the arrival pattern.
func TestSACKRangeProperties(t *testing.T) {
	for seed := range uint64(64) {
		rng := rand.New(rand.NewPCG(seed, 7))
		m := newMachine(t, nil)
		ready(t, m)
		now := core.Instant(0)
		next := uint32(0)
		sacks, multi := 0, 0
		for range 400 {
			now = now.Add(time.Duration(rng.IntN(4000)) * time.Microsecond)
			var e Event
			switch r := rng.IntN(20); {
			case r == 0:
				e = Event{Kind: Tick}
			case r == 1:
				e = Event{Kind: Read, Count: 8196}
			default:
				s := next + uint32(rng.IntN(6))
				if rng.IntN(4) == 0 && next > 8 {
					s = next - uint32(rng.IntN(8))
				}
				next = max(next, s) + uint32(rng.IntN(2))
				e = incoming(Data, s, "x")
			}
			for _, rs := range sackRanges(t, m.Step(e, now)) {
				sacks++
				if len(rs) > 1 {
					multi++
				}
				if len(rs) < 1 || len(rs) > 4 {
					t.Fatalf("seed %d: %d ranges", seed, len(rs))
				}
				for i, r := range rs {
					if !m.lastContiguous.Less(r.Start) || r.End.Less(r.Start) || i > 0 && !rs[i-1].End.Less(r.Start) {
						t.Fatalf("seed %d: ranges %v contiguous %v", seed, rs, m.lastContiguous)
					}
					for s := r.Start; ; s = s.Next() {
						if _, held := slices.BinarySearchFunc(m.rx, s, func(p rxPacket, s Sequence) int {
							if p.sequence == s {
								return 0
							}
							if p.sequence.Less(s) {
								return -1
							}
							return 1
						}); !held {
							t.Fatalf("seed %d: %v claims unheld %v", seed, rs, s)
						}
						if s == r.End {
							break
						}
					}
				}
			}
		}
		if seed == 0 && (sacks == 0 || multi == 0) {
			t.Fatal("no multi-range SACK2 generated", sacks, multi)
		}
	}
}

// One percent DATA loss plus five percent ACK loss: a lost SACK2 no longer
// forces resends of data the receiver already holds.
func TestSimulatorLostSACKDoesNotForceDuplicates(t *testing.T) {
	ack := sim.Link{MTU: 2000, LossPPM: 50000, Delay: 10 * time.Millisecond}
	p := newPair(t, 41, sim.Link{MTU: 2000, LossPPM: 10000, Delay: 10 * time.Millisecond}, func(c *Config) { c.TXBytes = 256 << 10 })
	p.ackLink = &ack
	p.run(time.Second)
	input := make([]byte, 4<<20)
	for i := range input {
		input[i] = byte(i * 7)
	}
	for offset := 0; offset < len(input); {
		n := min(8196, len(input)-offset, p.owners[0].Credit())
		if n > 0 {
			p.step(0, Event{Kind: Write, Data: input[offset : offset+n]}, p.clock.Now())
			offset += n
		}
		p.run(time.Duration(p.clock.Now()) + time.Millisecond)
	}
	p.run(time.Duration(p.clock.Now()) + 5*time.Second)
	dups := p.owners[1].Discards()[6]
	t.Log("dropped", p.network.Dropped, "duplicates", dups)
	if !bytes.Equal(input, p.output[1]) || len(p.failures) != 0 || p.network.Dropped == 0 {
		t.Fatalf("delivered %d/%d, failures=%v", len(p.output[1]), len(input), p.failures)
	}
	if dups > 10 {
		t.Fatal("duplicate DATA", dups)
	}
}
