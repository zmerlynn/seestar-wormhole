package rdt

import (
	"math"
	"math/bits"
	"time"
)

// LinkStats counts receive order, device resends and ACK output since the
// previous TakeLinkStats. SRTT, RTTVar, RTO and InFlight are gauges at that
// call. Counting never changes protocol behavior.
type LinkStats struct {
	// Stored DATA against the highest sequence seen: the next one, beyond a
	// gap, or below it. Reorder buckets first-transmission gap fills by
	// distance below the highest: 1, 2-8, 9-64, 65 and more.
	InOrder, GapOpen, GapFill uint64
	Reorder                   [4]uint64
	// Received DATA by tx_count: 1, 2, and anything else (3 or more, or wrapped).
	Transmissions [3]uint64
	// R093 split: already held in rx, or below nextRead.
	DuplicateHeld, DuplicateRead uint64
	// ACK2 and SACK2 Send actions; ACK2 requested at once for a duplicate; ACKs
	// requested by the 100ms fallback.
	ACK2, SACK2, DuplicateACK2, FallbackACKs uint64
	// Controls deferred for send capacity, and merges among them that lost
	// ACK information (the merge part of R088).
	Deferred, LostMerges uint64
	// From the first DATA awaiting acknowledgement to the next ACK Send action.
	ACKDelay          Latency
	SRTT, RTTVar, RTO time.Duration
	InFlight          uint64 // highest sequence seen minus lastContiguous
}

// TakeLinkStats returns the interval's counters with current gauges and
// starts a new interval.
func (m *Machine) TakeLinkStats() LinkStats {
	s := m.link
	m.link = LinkStats{}
	s.SRTT, s.RTTVar, s.RTO = m.srtt, m.rttvar, m.rto
	s.InFlight = span(m.ackNext, m.highNext)
	return s
}

// arrival classifies a stored DATA packet. Device first sends carry tx_count 1;
// a resend filling a gap measures loss recovery, not path reordering.
func (m *Machine) arrival(p Packet) {
	switch {
	case p.Sequence == m.highNext:
		m.link.InOrder++
		m.highNext = p.Sequence.Next()
	case m.highNext.Less(p.Sequence):
		m.link.GapOpen++
		m.highNext = p.Sequence.Next()
	default:
		m.link.GapFill++
		if p.Transmissions == 1 {
			// 1 is an adjacent swap; 8 covers a TCP-style three-packet
			// threshold; 64 is an 802.11 block-ack window. Beyond that is
			// more than one aggregate late, about 28ms at 2,300 packets/s.
			switch d := span(p.Sequence, m.highNext) - 1; {
			case d <= 1:
				m.link.Reorder[0]++
			case d <= 8:
				m.link.Reorder[1]++
			case d <= 64:
				m.link.Reorder[2]++
			default:
				m.link.Reorder[3]++
			}
		}
	}
}

// span counts sequences from a up to b, saturating beyond one high-word step.
func span(a, b Sequence) uint64 {
	if !a.Less(b) {
		return 0
	}
	if a.High == b.High {
		return uint64(b.Low - a.Low)
	}
	if b.High-a.High > 1 {
		return math.MaxUint64
	}
	return uint64(0xf0000000-a.Low) + 1 + uint64(b.Low)
}

const latencyBuckets = 96

// Latency is a fixed-size histogram of durations with four buckets per power
// of two microseconds, so a quantile is within 25%. Max is exact.
type Latency struct {
	buckets [latencyBuckets]uint32
	count   uint32
	max     time.Duration
}

// Add records one sample; negative durations count as zero.
func (l *Latency) Add(d time.Duration) {
	d = max(d, 0)
	us := uint64(d / time.Microsecond)
	b := int(us)
	if us >= 8 {
		e := bits.Len64(us) - 3
		b = min(4*e+int(us>>e), latencyBuckets-1)
	}
	if l.count < math.MaxUint32 {
		l.buckets[b]++
		l.count++
	}
	l.max = max(l.max, d)
}

// Count is the number of samples.
func (l *Latency) Count() int { return int(l.count) }

// Max is the largest sample.
func (l *Latency) Max() time.Duration { return l.max }

// Quantile is the upper bound of the bucket holding the q-th sample, at most Max.
func (l *Latency) Quantile(q float64) time.Duration {
	if l.count == 0 {
		return 0
	}
	rank := max(1, uint64(math.Ceil(q*float64(l.count))))
	seen := uint64(0)
	for b, n := range l.buckets {
		seen += uint64(n)
		if seen < rank {
			continue
		}
		upper := time.Duration(b+1) * time.Microsecond
		if b >= 8 {
			e := b/4 - 1
			upper = time.Duration((b%4+5)<<e) * time.Microsecond
		}
		if b == latencyBuckets-1 {
			return l.max
		}
		return min(upper, l.max)
	}
	return l.max
}
