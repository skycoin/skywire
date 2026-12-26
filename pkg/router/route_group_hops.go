// Package router pkg/router/route_group_hops.go c2-net-routing
package router

import (
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// RouteHops returns the route's visor public keys, first hop first and destination last.
func (rg *RouteGroup) RouteHops() []cipher.PubKey {
	rg.mu.Lock()
	defer rg.mu.Unlock()

	hops := make([]cipher.PubKey, 0, len(rg.legs)+1)
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp != nil {
			hops = append(hops, tp.Remote())
		}
	}
	// Add destination from the route descriptor
	hops = append(hops, rg.desc.DstPK())
	return hops
}

// SetForwardHops sets the complete forward route hops.
// This should be called after route setup to store the full route path.
func (rg *RouteGroup) SetForwardHops(hops []routing.Hop) {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	rg.forwardHops = hops
	// Also record them on the leg itself, for the per-leg mux view.
	if len(hops) > 0 {
		if idx := rg.legIndexLocked(hops[0].TpID); idx >= 0 {
			rg.legs[idx].hops = hops
		}
	}
}

// recordLegRoute stores the forward route on the leg of its first-hop transport, and the
// far end's first-hop transport from rev if rev is not empty. A gone leg records nothing.
func (rg *RouteGroup) recordLegRoute(fwd, rev []routing.Hop) {
	if len(fwd) == 0 {
		return
	}
	rg.mu.Lock()
	if idx := rg.legIndexLocked(fwd[0].TpID); idx >= 0 {
		rg.legs[idx].hops = fwd
		if len(rev) > 0 {
			rg.legs[idx].remoteTp = rev[0].TpID
		}
	}
	rg.mu.Unlock()
}

// remoteLegTransportIDs returns the far end's first-hop transport IDs of live legs, which
// the peer would refuse for a new aux leg. Callers must not hold rg.mu.
func (rg *RouteGroup) remoteLegTransportIDs() []uuid.UUID {
	if rg == nil {
		return nil
	}
	rg.mu.Lock()
	defer rg.mu.Unlock()
	var out []uuid.UUID
	for _, lg := range rg.legs {
		if lg.tp != nil && lg.remoteTp != uuid.Nil {
			out = append(out, lg.remoteTp)
		}
	}
	return out
}

// legHopsFor returns a copy of the full forward route for the leg on
// transport tpID (nil if not recorded). Callers must NOT hold rg.mu.
func (rg *RouteGroup) legHopsFor(tpID uuid.UUID) []routing.Hop {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return append([]routing.Hop(nil), rg.legHopsLocked(tpID)...)
}

// RouteHopDetails returns detailed information about each hop in the route,
// including transport IDs and types.
func (rg *RouteGroup) RouteHopDetails() []RouteHopInfo {
	rg.mu.Lock()
	defer rg.mu.Unlock()

	// Use stored forward hops if available (preferred - has complete route)
	if len(rg.forwardHops) > 0 {
		hops := make([]RouteHopInfo, len(rg.forwardHops))
		for i, hop := range rg.forwardHops {
			// Derive transport type from the transport ID
			// The ID is deterministically generated from (keyA, keyB, type)
			tpType := transport.TypeFromTransportID(hop.TpID, hop.From, hop.To)
			hops[i] = RouteHopInfo{
				TpID:   hop.TpID.String(),
				From:   hop.From.String(),
				To:     hop.To.String(),
				TpType: string(tpType),
			}
		}
		return hops
	}

	// Fallback: one first hop per leg. Legs are parallel routes, so each starts
	// at this visor, which is the descriptor's Dst (see LocalAddr).
	local := rg.localPK
	if local.Null() {
		local = rg.desc.DstPK()
	}
	hops := make([]RouteHopInfo, 0, len(rg.legs))
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp == nil {
			continue
		}
		hops = append(hops, RouteHopInfo{
			TpID:   tp.Entry.ID.String(),
			From:   local.String(),
			To:     tp.Remote().String(),
			TpType: string(tp.Entry.Type),
		})
	}
	return hops
}

// appendLegLocked adds one leg and returns its index. reverse is nil on a
// forward-only leg.
func (rg *RouteGroup) appendLegLocked(forward, reverse routing.Rule, tp *transport.ManagedTransport) int {
	rg.legs = append(rg.legs, groupLeg{tp: tp, fwd: forward, rvs: reverse})
	return len(rg.legs) - 1
}

// legByConsumeRuleLocked returns the leg whose reverse rule is routeID, or -1.
// A reverse-only rule belongs to no leg. Caller holds rg.mu.
func (rg *RouteGroup) legByConsumeRuleLocked(routeID routing.RouteID) int {
	for i := range rg.legs {
		if rv := rg.legs[i].rvs; rv != nil && rv.KeyRouteID() == routeID {
			return i
		}
	}
	return -1
}

// appendRules adds a forward/reverse rule pair and its transport as a new leg.
// reason names who asked for it and goes into the leg_added mux event.
func (rg *RouteGroup) appendRules(forward, reverse routing.Rule, tp *transport.ManagedTransport, reason string) {
	rg.mu.Lock()

	newIdx := rg.appendLegLocked(forward, reverse, tp)
	rg.resetLegLiveness(tpEntryID(tp))
	legs := len(rg.legs)

	// Rebuild transport weights when transports change
	if rg.mux != nil && len(rg.legs) > 1 {
		rg.mux.rebuildWeights(rg.legs)
	}
	rg.syncMuxLegsLocked()
	rg.noteLegEvent(MuxEventLegAdded, reason, MuxByLocal, newIdx, legs, tp, rg.legHopsLocked(tpEntryID(tp)))
	// Fire only for appended legs. BeforeDial and SelectRoute already covered the first leg.
	hookSet := rg.legChangeHook != nil && newIdx > 0
	rg.mu.Unlock()

	// A second leg is what the leg-gated loops were parked waiting for.
	rg.signalServiceWake()

	if hookSet {
		rg.fireLegChange("added", newIdx)
	}
}

// appendForwardLeg adds a forward leg without a reverse rule, for asymmetric mux. The
// caller discards the reverse rule (router.appendRouteAsymmetric) so it does not leak.
func (rg *RouteGroup) appendForwardLeg(forward routing.Rule, tp *transport.ManagedTransport, reason string) {
	rg.mu.Lock()

	newIdx := rg.appendLegLocked(forward, nil, tp)
	rg.resetLegLiveness(tpEntryID(tp))
	legs := len(rg.legs)

	if rg.mux != nil && len(rg.legs) > 1 {
		rg.mux.rebuildWeights(rg.legs)
	}
	rg.syncMuxLegsLocked()
	rg.noteLegEvent(MuxEventLegAdded, reason, MuxByLocal, newIdx, legs, tp, rg.legHopsLocked(tpEntryID(tp)))
	// As in appendRules, a group's first leg is not a leg change.
	hookSet := rg.legChangeHook != nil && newIdx > 0
	rg.mu.Unlock()

	// A second leg is what the leg-gated loops were parked waiting for.
	rg.signalServiceWake()

	if hookSet {
		rg.fireLegChange("added", newIdx)
	}
}

// appendReverseLeg adds a reverse rule with no forward leg, for asymmetric mux. It is kept
// in rvsOnly so no leg shifts, and the mux keeps no record of it.
func (rg *RouteGroup) appendReverseLeg(reverse routing.Rule) {
	rg.mu.Lock()
	defer rg.mu.Unlock()

	rg.rvsOnly = append(rg.rvsOnly, reverse)
}

// RouteHopInfo contains detailed information about a single hop in a route.
type RouteHopInfo struct {
	TpID   string `json:"tp_id"`   // Transport ID
	From   string `json:"from"`    // Source public key (full, never truncated)
	To     string `json:"to"`      // Destination public key (full, never truncated)
	TpType string `json:"tp_type"` // Transport type (stcpr, sudph, dmsg)
	// LatencyMS is the hop's transport RTT in ms. The first is measured locally, a single far
	// hop is derived from route RTT, and deeper hops are 0.
	LatencyMS float64 `json:"latency_ms,omitempty"`
}
