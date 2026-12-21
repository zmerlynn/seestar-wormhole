package proxy

import (
	"fmt"
	"slices"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/core"
	"github.com/zmerlynn/seestar-wormhole/internal/p2ptunnel"
	"github.com/zmerlynn/seestar-wormhole/internal/rdt"
)

// linkLoad is owner-only proxy load for transport_link_summary. Send instants
// form a FIFO because secureWrite completes Sends in secureTX order; the RDT
// send capacity (16) bounds them below the ring size.
type linkLoad struct {
	workPeak, securePeak int
	sendAt               [32]core.Instant
	sendHead, sendLen    int
	sendDone             rdt.Latency
	ports                map[uint16]*[2]uint64 // device-to-local, local-to-device bytes
	trailing             bool                  // the last interval reported traffic
}

func (x *stack) linkWork() {
	if x.f != nil && x.f.s != nil {
		x.link.workPeak = max(x.link.workPeak, len(x.f.s.work))
	}
}

func (x *stack) linkSend(now core.Instant) {
	x.link.securePeak = max(x.link.securePeak, len(x.secureTX))
	if x.link.sendLen < len(x.link.sendAt) {
		x.link.sendAt[(x.link.sendHead+x.link.sendLen)%len(x.link.sendAt)] = now
		x.link.sendLen++
	}
}

func (x *stack) linkSendComplete(now core.Instant) {
	if x.link.sendLen == 0 {
		return
	}
	x.link.sendDone.Add(time.Duration(now - x.link.sendAt[x.link.sendHead]))
	x.link.sendHead = (x.link.sendHead + 1) % len(x.link.sendAt)
	x.link.sendLen--
}

func (x *stack) linkBytes(channel byte, direction, n int) {
	c := x.channels[channel]
	if c == nil || n == 0 {
		return
	}
	if x.link.ports == nil {
		x.link.ports = make(map[uint16]*[2]uint64)
	}
	b := x.link.ports[c.port]
	if b == nil {
		b = new([2]uint64)
		x.link.ports[c.port] = b
	}
	b[direction] += uint64(n)
}

// linkSummary logs an interval with any nonzero machine counter or tunnel
// bytes. Heartbeats alone touch only the proxy's load and send completions,
// so those report only in the interval after one with traffic, which carries
// the completions and ACKs of DATA that arrived just before its tick.
func (x *stack) linkSummary() {
	var r rdt.LinkStats
	if x.reliable != nil {
		r = x.reliable.TakeLinkStats()
	}
	l := x.link
	x.link.workPeak, x.link.securePeak, x.link.sendDone, x.link.ports = 0, 0, rdt.Latency{}, nil
	counters := r
	counters.SRTT, counters.RTTVar, counters.RTO, counters.InFlight = 0, 0, 0, 0
	traffic := counters != rdt.LinkStats{} || len(l.ports) > 0
	x.link.trailing = traffic
	if !traffic && !(l.trailing && l.sendDone.Count() > 0) {
		return
	}
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	fields := []any{
		"data_in_order", r.InOrder, "data_gap_open", r.GapOpen, "data_gap_fill", r.GapFill,
		"reorder_1", r.Reorder[0], "reorder_2_8", r.Reorder[1], "reorder_9_64", r.Reorder[2], "reorder_65_up", r.Reorder[3],
		"data_tx_1", r.Transmissions[0], "data_tx_2", r.Transmissions[1], "data_tx_3_up", r.Transmissions[2],
		"dup_in_rx", r.DuplicateHeld, "dup_below_read", r.DuplicateRead,
		"ack2_sent", r.ACK2, "sack2_sent", r.SACK2, "ack2_duplicate", r.DuplicateACK2, "ack_fallback", r.FallbackACKs,
		"ack_delay_p50_ms", ms(r.ACKDelay.Quantile(0.5)), "ack_delay_p99_ms", ms(r.ACKDelay.Quantile(0.99)), "ack_delay_max_ms", ms(r.ACKDelay.Max()),
		"send_done_p50_ms", ms(l.sendDone.Quantile(0.5)), "send_done_p99_ms", ms(l.sendDone.Quantile(0.99)), "send_done_max_ms", ms(l.sendDone.Max()),
		"controls_deferred", r.Deferred, "ack_merge_lost", r.LostMerges,
		"work_queue_peak", l.workPeak, "secure_tx_peak", l.securePeak,
		"srtt_ms", ms(r.SRTT), "rttvar_ms", ms(r.RTTVar), "rto_ms", ms(r.RTO), "device_in_flight", r.InFlight,
	}
	ports := make([]uint16, 0, len(l.ports))
	for port := range l.ports {
		ports = append(ports, port)
	}
	slices.Sort(ports)
	for _, port := range ports {
		b := l.ports[port]
		fields = append(fields, fmt.Sprintf("port_%d_rx_bytes", port), b[0], fmt.Sprintf("port_%d_tx_bytes", port), b[1])
	}
	x.f.s.logger.Info("transport_link_summary", fields...)
}

// linkLocalData counts a local read only when it answers the channel's current
// ReadLocal token, the token the tunnel accepts; a stale stream's read on a
// reused channel is refused there and not counted here.
func (x *stack) linkLocalData(e p2ptunnel.Event) {
	c := x.channels[e.Channel]
	if c == nil || e.Token == 0 || e.Token != c.linkToken {
		return
	}
	c.linkToken = 0
	x.linkBytes(e.Channel, 1, len(e.Data))
}
