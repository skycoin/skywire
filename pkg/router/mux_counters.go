// Package router pkg/router/mux_counters.go c2-net-routing
//
// Package router mux_counters.go has process-lifetime tallies of mux transitions, which the
// bounded event ring would lose. Observability only.
package router

import "sync/atomic"

// MuxCounters is a snapshot of router-wide mux counters for `visor state --select mux` and
// `proxy mux info`.
type MuxCounters struct {
	// TunnelPromotions counts standby-tunnel promotions to active (a pool
	// tunnel flip) — every MuxEventTunnelPromoted recorded by noteTunnelEvent.
	TunnelPromotions uint64 `json:"tunnel_promotions"`
	// Own outbound re-homes. Failed adds our timeouts and refusals to acceptor refusals, not
	// failures after an ack. Received counts incoming requests.
	LegRehomesSent     uint64 `json:"leg_rehomes_sent"`
	LegRehomesReceived uint64 `json:"leg_rehomes_received"`
	LegRehomesAcked    uint64 `json:"leg_rehomes_acked"`
	LegRehomesFailed   uint64 `json:"leg_rehomes_failed"`
	// Splits count like re-homes. The Forwarded counters are control frames relayed as a middle
	// hop, and 0 at the first hop means the request died there.
	LegRehomesForwarded uint64 `json:"leg_rehomes_forwarded"`
	LegSplitsForwarded  uint64 `json:"leg_splits_forwarded"`
	// In-band control frames sent and received. Rising on both edges with no ack means the exit
	// refused, not that a hop dropped it.
	LegControlsInBandSent uint64 `json:"leg_controls_inband_sent"`
	LegControlsInBand     uint64 `json:"leg_controls_inband_received"`
	// LegGone* count leg-gone notices (leg_gone.go): sent per surviving leg,
	// received, and received ones that pruned a leg here.
	LegGoneSent       uint64 `json:"leg_gone_sent"`
	LegGoneReceived   uint64 `json:"leg_gone_received"`
	LegGonePruned     uint64 `json:"leg_gone_pruned"`
	LegSplitsSent     uint64 `json:"leg_splits_sent"`
	LegSplitsReceived uint64 `json:"leg_splits_received"`
	LegSplitsAcked    uint64 `json:"leg_splits_acked"`
	LegSplitsFailed   uint64 `json:"leg_splits_failed"`
	// Times the forward fan-out latch (unidir.go) turned on and off.
	ForwardFanoutEngaged  uint64 `json:"forward_fanout_engaged"`
	ForwardFanoutReleased uint64 `json:"forward_fanout_released"`
	// AEADFailures counts per-frame AEAD open failures across all route groups. The frame is
	// always dropped.
	AEADFailures uint64 `json:"aead_failures"`
	// DeliveryCRCFailures counts frames dropped on a bad CapDeliveryCRC trailer, a reassembly
	// defect. It must be 0 on a healthy mux.
	DeliveryCRCFailures uint64 `json:"delivery_crc_failures"`
}

// muxGlobalCounters holds the live atomics backing MuxCounters.
type muxGlobalCounters struct {
	tunnelPromotions      atomic.Uint64
	legRehomesSent        atomic.Uint64
	legRehomesReceived    atomic.Uint64
	legRehomesAcked       atomic.Uint64
	legRehomesFailed      atomic.Uint64
	legRehomesForwarded   atomic.Uint64
	legSplitsForwarded    atomic.Uint64
	legControlsInBandSent atomic.Uint64
	legControlsInBand     atomic.Uint64
	legGoneSent           atomic.Uint64
	legGoneReceived       atomic.Uint64
	legGonePruned         atomic.Uint64
	legSplitsSent         atomic.Uint64
	legSplitsReceived     atomic.Uint64
	legSplitsAcked        atomic.Uint64
	legSplitsFailed       atomic.Uint64
	forwardFanoutEngaged  atomic.Uint64
	forwardFanoutReleased atomic.Uint64
	aeadFailures          atomic.Uint64
	deliveryCRCFailures   atomic.Uint64
}

// noteAEADFailure records one AEAD open failure. Call it from the drop path.
func noteAEADFailure() { globalMuxCounters.aeadFailures.Add(1) }

// noteDeliveryCRCFailure records one frame dropped at delivery for a CRC
// mismatch (see routeMux.verifyDelivered).
func noteDeliveryCRCFailure() { globalMuxCounters.deliveryCRCFailures.Add(1) }

// globalMuxCounters is process-wide, since these events are router-wide.
var globalMuxCounters muxGlobalCounters

func (c *muxGlobalCounters) snapshot() MuxCounters {
	return MuxCounters{
		TunnelPromotions:      c.tunnelPromotions.Load(),
		LegRehomesSent:        c.legRehomesSent.Load(),
		LegRehomesReceived:    c.legRehomesReceived.Load(),
		LegRehomesAcked:       c.legRehomesAcked.Load(),
		LegRehomesFailed:      c.legRehomesFailed.Load(),
		LegRehomesForwarded:   c.legRehomesForwarded.Load(),
		LegSplitsForwarded:    c.legSplitsForwarded.Load(),
		LegControlsInBandSent: c.legControlsInBandSent.Load(),
		LegControlsInBand:     c.legControlsInBand.Load(),
		LegGoneSent:           c.legGoneSent.Load(),
		LegGoneReceived:       c.legGoneReceived.Load(),
		LegGonePruned:         c.legGonePruned.Load(),
		LegSplitsSent:         c.legSplitsSent.Load(),
		LegSplitsReceived:     c.legSplitsReceived.Load(),
		LegSplitsAcked:        c.legSplitsAcked.Load(),
		LegSplitsFailed:       c.legSplitsFailed.Load(),
		ForwardFanoutEngaged:  c.forwardFanoutEngaged.Load(),
		ForwardFanoutReleased: c.forwardFanoutReleased.Load(),
		AEADFailures:          c.aeadFailures.Load(),
		DeliveryCRCFailures:   c.deliveryCRCFailures.Load(),
	}
}

// MuxCountersSnapshot reads the process-wide counters without a router.
func MuxCountersSnapshot() MuxCounters { return globalMuxCounters.snapshot() }

// MuxCounters implements Router.
func (r *router) MuxCounters() MuxCounters {
	return globalMuxCounters.snapshot()
}
