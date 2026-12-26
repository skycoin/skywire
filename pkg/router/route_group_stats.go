// Package router pkg/router/route_group_stats.go c2-net-routing
package router

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// MuxStats returns a point-in-time snapshot of the rg's per-leg
// counters paired with each leg's transport identity.
func (rg *RouteGroup) MuxStats() MuxInfo {
	info := MuxInfo{Desc: rg.desc, FarEndPK: rg.farEndPK(), Events: rg.ownEvents.lastN(rg.knInt(routersettings.MuxEventsPerGroup))}
	info.AppName = rg.AppName()
	info.KnobApp = rg.knobs().App()
	rg.mu.Lock()
	if rg.mux != nil {
		info.MuxEnabled = true
		info.SACKEnabled = rg.mux.sackEnabled
		info.HOLRetxEnabled = rg.mux.holRetxEnabled
		info.Distribution = rg.mux.distributionMode().String()
		info.ReorderPending = rg.mux.reorderPending()
		info.ReorderGapAge = rg.mux.gapAge()
		info.WriteSeq = rg.mux.writeSeqValue()
		info.FECEnabled = rg.mux.fecEnabled
		info.FECRepairBytesSent = rg.mux.fecRepairBytesSent.Load()
		info.FECRepairBytesRecv = rg.mux.fecRepairBytesRecv.Load()
		info.FECReconstructs = rg.mux.fecReconstructs.Load()
		info.Directional, info.Flipped = rg.mux.dirState()
		if info.Directional {
			info.FlipPinned = flipPinString(rg.mux.flipPinMode())
		}
	}
	info.PerFrameNoise = rg.perFrameNoiseActive
	info.TunnelRole = rg.tunnelRole
	info.LegReserve = rg.legReserve
	if !rg.createdAt.IsZero() {
		info.AgeMS = float64(time.Since(rg.createdAt)) / float64(time.Millisecond)
	}
	tpsCopy := legTransports(rg.legs)
	rg.mu.Unlock()

	var stats []LegStats
	if rg.mux != nil {
		stats = rg.mux.snapshotLegs()
	}

	dstPK := rg.desc.DstPK()
	info.Legs = make([]MuxLeg, 0, len(tpsCopy))
	for i, tp := range tpsCopy {
		leg := MuxLeg{}
		if i < len(stats) {
			leg.LegStats = stats[i]
		} else {
			leg.Index = i
		}
		if tp != nil {
			leg.TransportID = tp.Entry.ID.String()
			leg.TpType = string(tp.Entry.Type)
			leg.RemotePK = tp.Remote().String()
			leg.Source = rg.poolLegSource(tp.Entry.ID)
			leg.CapacityPriorBps = throughputPrior(tp)
			leg.LatencyMS = tp.GetLatency()
			// TRUE end-to-end route latency (all hops), from the leg-liveness
			// pong — distinct from the first-hop transport RTT above.
			leg.RouteLatencyMS = rg.legEndToEndLatencyMs(tp.Entry.ID)
			if rg.mux != nil {
				leg.AckDelayMS = rg.mux.ackDelayMsTp(tp.Entry.ID)
				if rg.mux.tpSelector != nil {
					leg.InflightBytes, leg.WindowBytes = rg.mux.tpSelector.LegWindow(i)
				}
			}
			// Direct means the first hop reaches the far endpoint. Check both descriptor ends, since the
			// local visor may be Dst. A relayed leg matches neither.
			leg.Direct = tp.Remote() == dstPK || tp.Remote() == rg.desc.SrcPK()
			leg.Alive = !tp.Closed()
			// Full forward route for this leg with per-hop latency. legHopsFor takes rg.mu itself.
			if hops := rg.legHopsFor(tp.Entry.ID); len(hops) > 0 {
				leg.Hops = make([]RouteHopInfo, len(hops))
				for hi, h := range hops {
					leg.Hops[hi] = RouteHopInfo{
						TpID:   h.TpID.String(),
						From:   h.From.String(),
						To:     h.To.String(),
						TpType: string(transport.TypeFromTransportID(h.TpID, h.From, h.To)),
					}
				}
				leg.Hops[0].LatencyMS = leg.LatencyMS
				// On a direct leg prefer the smoothed end-to-end latency, since GetLatency is a raw 60s
				// sample where one spike sticks.
				if leg.Direct && leg.RouteLatencyMS > 0 {
					leg.Hops[0].LatencyMS = leg.RouteLatencyMS
				} else if len(leg.Hops) == 2 && leg.RouteLatencyMS > leg.LatencyMS {
					leg.Hops[1].LatencyMS = leg.RouteLatencyMS - leg.LatencyMS
				}
			}
		}
		if rg.mux != nil {
			leg.Standby = rg.mux.isLegStandby(i)
		}
		info.Legs = append(info.Legs, leg)
	}
	if rg.mux != nil {
		info.Recovery = rg.recoverySnapshot(info.Legs)
	}
	return info
}

// recoverySnapshot returns the loss-recovery counters, with legs giving RetxSent. Atomic
// loads and the retx buffer mutex make it safe beside the data path.
func (rg *RouteGroup) recoverySnapshot(legs []MuxLeg) *MuxRecovery {
	m := rg.mux
	if m == nil {
		return nil
	}
	held, minSeq, maxSeq := m.retxStats()
	rec := &MuxRecovery{
		WriteSeq:           m.writeSeqValue(),
		RetxHeld:           held,
		RetxMinSeq:         minSeq,
		RetxMaxSeq:         maxSeq,
		RetxSkippedMissing: m.retxSkippedMissing.Load(),
		RetxReqSACK:        m.retxReqSACK.Load(),
		RetxReqHOL:         m.retxReqHOL.Load(),
		RetxReqFlush:       m.retxReqFlush.Load(),
		RetxDeferredYoung:  m.retxDeferredYoung.Load(),
		RetxSendErrors:     m.retxSendErrors.Load(),
		SendWindowWaits:    m.sendWindowWaits.Load(),
		SendWindowTimeouts: m.sendWindowTimeouts.Load(),
		TLPProbes:          m.tlpProbes.Load(),
		SACKsRecv:          m.sacksRecv.Load(),
		LastSACKRecvMsAgo:  msSinceNano(&m.lastSACKRecvNano),
		LastSACKRecvContig: m.lastAckedContig.Load(),
		ReorderNextSeq:     m.reorderNextSeq(),
		ReorderPending:     m.reorderPending(),
		ReorderDrops:       m.reorderDrops.Load(),
		GapAgeMS:           float64(m.gapAge()) / float64(time.Millisecond),
		SACKsSent:          m.sacksSent.Load(),
		SACKSendErrors:     m.sackSendErrors.Load(),
		LastSACKSentMsAgo:  msSinceNano(&m.lastSACKSentNano),
		WedgeTicks:         rg.reorderWedgeTicks.Load(),
		Wedges:             rg.reorderWedges.Load(),
		LongestWedgeMS:     rg.reorderWedgeLongestMs.Load(),
	}
	for _, leg := range legs {
		rec.RetxSent += leg.Retransmits
	}
	return rec
}

// MuxInfo is a snapshot of one route group's mux state with per-leg counters, returned by
// Router.MuxInfo for `cli proxy mux-info`.
type MuxInfo struct {
	// Desc identifies the route group.
	Desc routing.RouteDescriptor
	// FarEndPK is the other end of Desc. Desc.DstPK() is the local visor on both sides, so do
	// not read it as the far end.
	FarEndPK cipher.PubKey
	// MuxEnabled is false for non-mux'd rg's; the per-leg counters
	// are still populated for the single transport in that case.
	MuxEnabled bool
	// SACKEnabled is true when the peers negotiated SACK retx.
	SACKEnabled bool
	// HOLRetxEnabled is true when the peers negotiated CapHOLRetx, resending the blocking seq
	// on the fastest leg after about one fast-leg RTT.
	HOLRetxEnabled bool
	// PerFrameNoise is true when both ends negotiated CapPerFrameNoise, sealing each data frame
	// under its sequence nonce. False means stream noise.
	PerFrameNoise bool
	// AppName is the app that dialed the group, the key for its session shape and move history.
	// Unlike KnobApp it is set without an override.
	AppName string
	// KnobApp names the app whose `route settings --app` override this group used, empty for
	// visor-wide values.
	KnobApp string
	// Directional means CapUniDir is active. Unless Flipped, upload rides the direct leg and
	// download the multihop legs. Both are false without it.
	Directional bool
	Flipped     bool
	// FlipPinned is the manual direction pin: "auto" (default), "default" or "flipped". Empty
	// on a non-directional mux.
	FlipPinned string
	// Distribution is the transportSelector weight mode spreading packets across legs. Empty
	// for a non-mux group.
	Distribution string
	// ReorderPending counts packets buffered out of order. A rising count with a growing
	// ReorderGapAge means a stalled leg.
	ReorderPending int
	ReorderGapAge  time.Duration
	// WriteSeq is the total DATA frames this mux has emitted outbound — a cheap
	// aggregate send-progress counter across all legs.
	WriteSeq uint32
	// FEC telemetry, with FECEnabled set when both ends negotiated CapFEC. Repair bytes are the
	// true overhead, and FECReconstructs counts recovered frames.
	FECEnabled         bool
	FECRepairBytesSent uint64
	FECRepairBytesRecv uint64
	FECReconstructs    uint64
	// Legs is in legs order. One entry per active mux leg.
	Legs []MuxLeg
	// Events is the group's last muxEventsPerGroup leg changes with reasons, oldest first. The
	// full ring is diag.mux_events in `visor state`.
	Events []MuxEvent
	// Recovery is the loss-recovery view (sender retransmit machinery +
	// receiver reorder frontier). Nil for a group with no mux.
	Recovery *MuxRecovery
	// TunnelRole is the dialing app's "active" or "standby" label, empty on the accepting end.
	// AgeMS is the group's age, the audition age of a pooled standby.
	AgeMS      float64
	TunnelRole string
	// DisjointRoutes counts routes to the far end sharing no intermediate or first hop
	// (router.disjointRouteBound). 0 until counted.
	DisjointRoutes int
	// LegReserve is a standby group a leg split built: a chain the pool may
	// compose back in as a leg, but not a tunnel the app can promote.
	LegReserve bool
	// Shape is the active tunnels' leg widths ("4x1" or "n1,n2"). ShapeTarget and ShapeSource
	// give the advisory target. Empty unless an active tunnel (docs/design/mux-shape-axis.md).
	Shape       string
	ShapeTarget string
	ShapeSource string
	// ShapeTunnels is the number of active tunnels the target asks for, 0 under mux.shape=auto
	// (docs/design/mux-shape-axis.md step 6).
	ShapeTunnels int
	// LastMove is the latest shape move and MoveCounts the tally by the four move names.
	// Both are nil if the session never moved.
	LastMove   *MuxShapeMove
	MoveCounts map[string]uint64
}

// MuxRecovery is a group's loss-recovery state, sender and receiver side by side, so a
// reorder wedge can be diagnosed from either end.
type MuxRecovery struct {
	// Sender side. A peer frontier below RetxMinSeq can never be healed. LastSACKRecvMsAgo is
	// -1 if no SACK ever arrived.
	WriteSeq           uint32 `json:"write_seq"`
	RetxHeld           int    `json:"retx_held"`
	RetxMinSeq         uint32 `json:"retx_min_seq"`
	RetxMaxSeq         uint32 `json:"retx_max_seq"`
	RetxSent           uint64 `json:"retx_sent"`
	RetxSkippedMissing uint64 `json:"retx_skipped_missing"`
	RetxReqSACK        uint64 `json:"retx_req_sack"`
	RetxReqHOL         uint64 `json:"retx_req_hol"`
	RetxReqFlush       uint64 `json:"retx_req_flush"`
	// RetxDeferredYoung counts SACK holes not resent because the frame is younger than its
	// leg's delay basis.
	RetxDeferredYoung uint64 `json:"retx_deferred_young"`
	RetxSendErrors    uint64 `json:"retx_send_errors"`
	// SendWindowWaits counts writers parked at the per-leg send window, SendWindowTimeouts those
	// that gave up after sendWindowWaitMax and sent anyway.
	SendWindowWaits    uint64  `json:"send_window_waits"`
	SendWindowTimeouts uint64  `json:"send_window_timeouts"`
	TLPProbes          uint64  `json:"tlp_probes"`
	SACKsRecv          uint64  `json:"sacks_recv"`
	LastSACKRecvMsAgo  float64 `json:"last_sack_recv_ms_ago"`
	LastSACKRecvContig uint32  `json:"last_sack_recv_contig"`
	// Receiver side. SACK ms-ago is -1 if none sent and WedgeTicks 0 if not wedged.
	// ReorderDrops are never SACKed, so each needs a retransmit.
	ReorderNextSeq    uint32  `json:"reorder_next_seq"`
	ReorderPending    int     `json:"reorder_pending"`
	ReorderDrops      uint64  `json:"reorder_drops"`
	GapAgeMS          float64 `json:"gap_age_ms"`
	SACKsSent         uint64  `json:"sacks_sent"`
	SACKSendErrors    uint64  `json:"sack_send_errors"`
	LastSACKSentMsAgo float64 `json:"last_sack_sent_ms_ago"`
	WedgeTicks        int64   `json:"wedge_ticks"`
	Wedges            uint64  `json:"wedges"`
	LongestWedgeMS    int64   `json:"longest_wedge_ms"`
}

// MuxLeg pairs per-leg counters with transport identity. The transport's counters cover all
// route groups, while LegStats covers only this one.
type MuxLeg struct {
	LegStats
	TransportID string `json:"transport_id"`
	TpType      string `json:"tp_type"`
	RemotePK    string `json:"remote_pk"`
	// Source says where a leg not dialed by this group came from, such as a standby re-homed
	// (pool_arbiter.go). Empty for a dialed leg.
	Source string `json:"source,omitempty"`
	// LatencyMS is the first-hop transport RTT in ms. For the whole path use RouteLatencyMS.
	LatencyMS float64 `json:"latency_ms"`
	// RouteLatencyMS is the EWMA end-to-end RTT in ms from the liveness pong, which policies
	// judge by. Zero until the first pong.
	RouteLatencyMS float64 `json:"route_latency_ms"`
	// AckDelayMS is the leg's EWMA send-to-ack delay in ms (0 = no sample), used by
	// rackThresholdFor.
	AckDelayMS float64 `json:"ack_delay_ms"`
	// InflightBytes / WindowBytes: the leg's real unacknowledged bytes and the
	// per-leg send window they are bounded by (0 when not a predictive mode).
	InflightBytes float64 `json:"inflight_bytes"`
	WindowBytes   float64 `json:"window_bytes"`
	// Direct is true when the first hop goes straight to the destination, false if relayed.
	Direct bool `json:"direct"`
	// Alive is false once the transport closes. Standby legs keep rules but are not sent on
	// (docs/warm_standby_legs_rfc.md).
	Alive   bool `json:"alive"`
	Standby bool `json:"standby"`
	// Hops is the full forward route with full PKs and per-hop latency where known. Empty if
	// the path was not recorded.
	Hops []RouteHopInfo `json:"hops,omitempty"`
	// CapacityPriorBps is the pool arbiter's prior throughput estimate, used to rank an
	// unmeasured standby. GoodputBps is the live measure.
	CapacityPriorBps float64 `json:"capacity_prior_bps,omitempty"`
}
