// Package router pkg/router/mux_events.go c2-net-routing
// mux_events.go holds the router's bounded history of route-group and mux-leg
// changes.
package router

import (
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// MuxEvent is one entry in the router's bounded history of group and leg changes with their
// reasons, shown by `visor state --select diag` and `proxy mux info`.
type MuxEvent struct {
	At    time.Time `json:"at"`
	Event string    `json:"event"`
	// App is the app name the route group was tagged with at dial time
	// (SetAppName), e.g. "via0281a102". Empty on the accept side.
	App string `json:"app,omitempty"`
	// Desc identifies the route group the event belongs to.
	Desc routing.RouteDescriptorFields `json:"desc"`
	// By names who decided: "local", "remote", "operator", "adaptive"
	// (liveness/self-heal) or "policy" (routing-policy rotation hook).
	By string `json:"by,omitempty"`
	// LegIndex is the leg's index at the moment of the event (-1 for
	// whole-group events); Legs is how many legs the group had AFTER it.
	LegIndex int `json:"leg_index"`
	Legs     int `json:"legs"`
	// TpID/TpType/Remote describe the leg's FIRST hop — the transport this
	// visor owns. Zero for whole-group events.
	TpID   uuid.UUID     `json:"tp_id,omitempty"`
	TpType string        `json:"tp_type,omitempty"`
	Remote cipher.PubKey `json:"remote_pk,omitempty"`
	// Hops is the leg's full forward path when the route group recorded one
	// (recordLegRoute); nil for a leg whose path was never stored.
	Hops []RouteHopInfo `json:"hops,omitempty"`
	// Reason is what decided the event, in the deciding code's words.
	Reason string `json:"reason,omitempty"`
}

// Mux event kinds.
const (
	MuxEventGroupCreated = "group_created"
	MuxEventGroupClosed  = "group_closed"
	MuxEventLegAdded     = "leg_added"
	MuxEventLegRemoved   = "leg_removed"
	MuxEventLegDropped   = "leg_dropped"
	MuxEventLegParked    = "leg_parked"
	// MuxEventLegPromoted is a warm standby leg becoming active, the counterpart of
	// MuxEventLegParked.
	MuxEventLegPromoted = "leg_promoted"
	// MuxEventParkTrialFailed is a shared-bottleneck park that goodput refuted. Reason has both
	// rates and the exemption, and leg_promoted follows.
	MuxEventParkTrialFailed = "park_trial_failed"
	// MuxEventSBDRuling is a shared-bottleneck ruling not acted on because demotion is off
	// (sbdDemoteDefault). Reason has the statistics and rate.
	MuxEventSBDRuling = "sbd_ruling"
	// MuxEventLegStalled is a stalled leg seen by the side that does not own the active set, so
	// it does not park it.
	MuxEventLegStalled    = "leg_stalled"
	MuxEventLegAddFailed  = "leg_add_failed"
	MuxEventPrimaryRehome = "primary_rehomed"
	// MuxEventForwardRehomed is the forward direction moving to another leg. Many of these mean
	// flapping, which --forward-switch-margin limits.
	MuxEventForwardRehomed = "forward_rehomed"
	// MuxEventForwardFanout and ...Confined bracket the forward direction's load-triggered
	// fan-out over sibling legs (unidir.fanout_engage).
	MuxEventForwardFanout   = "forward_fanout"
	MuxEventForwardConfined = "forward_confined"
	// MuxEventReorderWedge and ...Cleared bracket a receive frontier stuck past reorderTimeout.
	// They are group events (LegIndex -1).
	MuxEventReorderWedge        = "reorder_wedge"
	MuxEventReorderWedgeCleared = "reorder_wedge_cleared"
	// MuxEventDialDecision records a DiversifyTransports dial's route-choice trail, once per
	// group.
	MuxEventDialDecision = "dial_decision"

	// MuxEventPoolLegTaken and ...Released bracket a loaded tunnel borrowing a pooled chain as a
	// mux leg (pool_arbiter.go).
	MuxEventPoolLegTaken    = "pool_leg_taken"
	MuxEventPoolLegReleased = "pool_leg_released"

	// Tunnel events come from the app via NoteTunnelEvent (LegIndex 0). Promoted and parked move
	// a tunnel between sets, and retired starts a failover.
	MuxEventTunnelPromoted = "tunnel_promoted"
	MuxEventTunnelParked   = "tunnel_parked"
	MuxEventTunnelRetired  = "tunnel_retired"
	// MuxEventTunnelConsumed is a standby tunnel re-homed into an active group, not lost, so the
	// app must not redial.
	MuxEventTunnelConsumed = "tunnel_consumed"
	// MuxEventTunnelSnubbed and ...Unsnubbed bracket the sit-out of a tunnel with outstanding
	// chunks and no progress. It is retried with one chunk.
	MuxEventTunnelSnubbed   = "tunnel_snubbed"
	MuxEventTunnelUnsnubbed = "tunnel_unsnubbed"

	// MuxEventLegProbeOnly and ...LegFullShare mark a leg cut to probes or restored
	// (--leg-starve-ratio). It is not a park.
	MuxEventLegProbeOnly = "leg_probe_only"
	MuxEventLegFullShare = "leg_full_share"
)

// Mux event initiators (MuxEvent.By).
const (
	MuxByLocal    = "local"
	MuxByRemote   = "remote"
	MuxByOperator = "operator"
	MuxByAdaptive = "adaptive"
	MuxByPolicy   = "policy"
	// MuxByPeer marks a park or promotion the remote decided over CapLegState, unlike
	// MuxByRemote, which is a remote teardown.
	MuxByPeer = "peer"
)

// MuxEventRingSize is how many mux events the router keeps.
const MuxEventRingSizeDefault = 256

// muxEventsPerGroup is how many of a group's events go in its MuxStats snapshot.
const muxEventsPerGroupDefault = 8

type muxEventRing struct {
	mu   sync.Mutex
	buf  []MuxEvent
	next int
	full bool
	// perGroup marks a ring owned by one group, sized by mux.event_ring_per_group, so a chatty
	// group evicts only its own history.
	perGroup bool
}

func (r *muxEventRing) add(e MuxEvent) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if want := r.size(); r.buf == nil || len(r.buf) != want {
		r.resizeLocked(want)
	}
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
}

// snapshot returns the events oldest first.
func (r *muxEventRing) snapshot() []MuxEvent {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.orderedLocked()
}

// forDesc returns the last n events belonging to desc, oldest first.
func (r *muxEventRing) forDesc(desc routing.RouteDescriptor, n int) []MuxEvent {
	if r == nil || n <= 0 {
		return nil
	}
	all := r.snapshot()
	out := make([]MuxEvent, 0, n)
	for i := len(all) - 1; i >= 0 && len(out) < n; i-- {
		if all[i].Desc.SrcPK != desc.SrcPK() || all[i].Desc.DstPK != desc.DstPK() ||
			all[i].Desc.SrcPort != desc.SrcPort() || all[i].Desc.DstPort != desc.DstPort() {
			continue
		}
		out = append(out, all[i])
	}
	// out is newest-first; reverse into the oldest-first order every other
	// event view uses.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// MuxEvents implements Router. Returns the route-group/mux-leg history,
// oldest first.
func (r *router) MuxEvents() []MuxEvent {
	return r.muxEvents.snapshot()
}

// noteMuxEvent stamps e with the group's identity and records it. It is nil-safe and takes
// no locks, so rg.mu may be held or not.
func (rg *RouteGroup) noteMuxEvent(e MuxEvent) {
	if rg == nil || rg.muxEvents == nil {
		return
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.App = rg.appName
	e.Desc = routing.RouteDescriptorFields{
		DstPK:   rg.desc.DstPK(),
		SrcPK:   rg.desc.SrcPK(),
		DstPort: rg.desc.DstPort(),
		SrcPort: rg.desc.SrcPort(),
	}
	rg.muxEvents.add(e)
	// Also add to the group's own ring, which its mux info reads.
	rg.ownEvents.add(e)
}

// noteLegEvent is noteMuxEvent for a leg, filling transport fields from tp (may be nil) and
// the path from hops.
func (rg *RouteGroup) noteLegEvent(kind, reason, by string, idx, legs int, tp *transport.ManagedTransport, hops []routing.Hop) {
	e := MuxEvent{Event: kind, Reason: reason, By: by, LegIndex: idx, Legs: legs, Hops: hopInfos(hops)}
	if tp != nil {
		e.TpID = tp.Entry.ID
		e.TpType = string(tp.Entry.Type)
		e.Remote = tp.Remote()
	}
	rg.noteMuxEvent(e)
}

// noteForwardRehome records the forward direction changing leg. It runs from the send path
// with rg.mu held, so it must take no locks.
func (rg *RouteGroup) noteForwardRehome(prev, next int, tp *transport.ManagedTransport, legs int, reason string) {
	if prev == next {
		return
	}
	rg.noteLegEvent(MuxEventForwardRehomed, reason, MuxByAdaptive, next, legs, tp, nil)
}

// noteForwardFanout records fan-out on or off. It is called with or without rg.mu held, so
// it must not call legCount.
func (rg *RouteGroup) noteForwardFanout(on bool, idx int, reason string) {
	kind := MuxEventForwardConfined
	if on {
		kind = MuxEventForwardFanout
		globalMuxCounters.forwardFanoutEngaged.Add(1)
	} else {
		globalMuxCounters.forwardFanoutReleased.Add(1)
	}
	rg.noteMuxEvent(MuxEvent{Event: kind, Reason: reason, By: MuxByAdaptive, LegIndex: idx})
}

// noteLegProbeRuling records a leg cut to probes or restored. It is called with neither
// legMu nor rg.mu held.
func (rg *RouteGroup) noteLegProbeRuling(idx, legs int, tp *transport.ManagedTransport, probeOnly bool, reason string) {
	kind := MuxEventLegFullShare
	if probeOnly {
		kind = MuxEventLegProbeOnly
	}
	rg.noteLegEvent(kind, reason, MuxByAdaptive, idx, legs, tp, nil)
}

// noteTunnelEvent records an app-decided tunnel event, adding the first-hop transport and
// path. It takes rg.mu, so callers must not hold it.
func (rg *RouteGroup) noteTunnelEvent(kind, reason string) {
	if rg == nil {
		return
	}
	if kind == MuxEventTunnelPromoted {
		globalMuxCounters.tunnelPromotions.Add(1)
	}
	rg.mu.Lock()
	var tp *transport.ManagedTransport
	if len(rg.legs) > 0 {
		tp = rg.legs[0].tp
	}
	var hops []routing.Hop
	if tp != nil {
		hops = rg.legHopsLocked(tp.Entry.ID)
	}
	legs := len(rg.legs)
	rg.mu.Unlock()
	rg.noteLegEvent(kind, reason, MuxByAdaptive, 0, legs, tp, hops)
}

// legHopsLocked returns the recorded forward path of the leg on tpID, nil when
// the group has no such leg. Callers MUST hold rg.mu.
func (rg *RouteGroup) legHopsLocked(tpID uuid.UUID) []routing.Hop {
	if idx := rg.legIndexLocked(tpID); idx >= 0 {
		return rg.legs[idx].hops
	}
	return nil
}

// tpEntryID is tp.Entry.ID for a transport that may be nil.
func tpEntryID(tp *transport.ManagedTransport) uuid.UUID {
	if tp == nil {
		return uuid.UUID{}
	}
	return tp.Entry.ID
}

// setCloseReason sets the group_closed event's reason, to call just before Close(). It has
// its own mutex, so rg.mu may be held or not.
func (rg *RouteGroup) setCloseReason(reason string) {
	if rg == nil {
		return
	}
	rg.closeReasonMu.Lock()
	rg.closeReason = reason
	rg.closeReasonMu.Unlock()
}

// takeCloseReason returns the reason set by setCloseReason, or fallback.
func (rg *RouteGroup) takeCloseReason(fallback string) string {
	rg.closeReasonMu.Lock()
	defer rg.closeReasonMu.Unlock()
	if rg.closeReason == "" {
		return fallback
	}
	return rg.closeReason
}

// hopInfos projects a route's hops into the display shape the rest of the mux
// views use (full PKs, per-hop transport type derived from the transport ID).
func hopInfos(hops []routing.Hop) []RouteHopInfo {
	if len(hops) == 0 {
		return nil
	}
	out := make([]RouteHopInfo, len(hops))
	for i, h := range hops {
		out[i] = RouteHopInfo{
			TpID:   h.TpID.String(),
			From:   h.From.String(),
			To:     h.To.String(),
			TpType: string(transport.TypeFromTransportID(h.TpID, h.From, h.To)),
		}
	}
	return out
}

// legCount is the number of legs the group currently holds. Callers must NOT
// hold rg.mu.
func (rg *RouteGroup) legCount() int {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return len(rg.legs)
}

// activatePinnedLeg promotes an operator-pinned leg out of standby and tells the peer, as
// nothing else may. No-op for primary, unknown or active legs.
func (rg *RouteGroup) activatePinnedLeg(tpID uuid.UUID) {
	// Unconditional: the leg's standby slot may not exist yet (the slice grows
	// lazily, see setLegStandby), so "not standby" here does not mean active.
	idx, tp, ok := rg.setLegStandbyByID(tpID, false)
	if !ok {
		return
	}
	// An operator's pin overrides an adaptive park, so legParkMinHold does not apply.
	rg.clearAdaptivePark(tpID)
	rg.sendLegStateByID(tpID, false)
	rg.noteLegEvent(MuxEventLegPromoted, "operator: pinned leg active", MuxByOperator, idx, rg.legCount(), tp, nil)
}

// size is the ring's capacity, mux.event_ring_size for the router ring or
// mux.event_ring_per_group for a group ring.
func (r *muxEventRing) size() int {
	if r.perGroup {
		return routersettings.MuxEventRingPerGroup.Int()
	}
	return routersettings.MuxEventRingSize.Int()
}

// resizeLocked re-sizes the ring to n, keeping the newest min(n, held) events
// in order. Caller holds r.mu.
func (r *muxEventRing) resizeLocked(n int) {
	if n <= 0 {
		return
	}
	held := r.orderedLocked()
	if len(held) > n {
		held = held[len(held)-n:]
	}
	r.buf = make([]MuxEvent, n)
	copy(r.buf, held)
	r.next = len(held) % n
	r.full = len(held) == n
}

// orderedLocked returns the held events oldest first. Caller holds r.mu.
func (r *muxEventRing) orderedLocked() []MuxEvent {
	if r.buf == nil {
		return nil
	}
	if !r.full {
		return append([]MuxEvent(nil), r.buf[:r.next]...)
	}
	out := make([]MuxEvent, 0, len(r.buf))
	out = append(out, r.buf[r.next:]...)
	out = append(out, r.buf[:r.next]...)
	return out
}

// lastN returns the newest n events of this ring, oldest first.
func (r *muxEventRing) lastN(n int) []MuxEvent {
	if r == nil || n <= 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all := r.orderedLocked()
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all
}
