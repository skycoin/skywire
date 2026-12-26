// Package router pkg/router/router_mux_ops.go c2-net-routing
// router_mux_ops.go contains mux route operations on the router.
package router

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// appendRouteAsymmetric appends an aux leg's forward and/or reverse rules, deleting the
// unused side's rule at once.
func (r *router) appendRouteAsymmetric(nrg *NoiseRouteGroup, rules routing.EdgeRules, addFwd, addRev bool) error {
	if !addFwd && !addRev {
		// Neither direction wanted — delete both rules and skip.
		r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
		return nil
	}

	if err := r.SaveRoutingRules(rules.Forward, rules.Reverse); err != nil {
		return fmt.Errorf("SaveRoutingRules: %w", err)
	}

	// Forward leg requires the transport (writes) + DMSG safety check.
	if addFwd {
		nextTpID := rules.Forward.NextTransportID()
		tp := r.tm.Transport(nextTpID)
		if tp == nil {
			r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
			return fmt.Errorf("transport %s not found for additional mux route", nextTpID)
		}
		if tp.Entry.Type == tptypes.DMSG {
			r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
			return errors.New("refusing to append DMSG transport to mux route group")
		}
		nrg.rg.mu.Lock()
		for _, lg := range nrg.rg.legs {
			existing := lg.tp
			if existing == nil {
				continue
			}
			if existing.Entry.Type == tptypes.DMSG {
				nrg.rg.mu.Unlock()
				r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
				return errors.New("refusing to mux: route group already contains a DMSG transport")
			}
			// No two legs may share a transport, or the data plane stalls. The finder fallback can
			// return leg 1's again, so reject it.
			if existing.Entry.ID == nextTpID {
				nrg.rg.mu.Unlock()
				r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
				return fmt.Errorf("refusing to append mux leg over transport %s already in the group", nextTpID)
			}
		}
		nrg.rg.mu.Unlock()
		// A paired leg goes in under one lock so its rules cannot be split by
		// another append.
		rg := nrg.rg
		if addRev {
			rg.appendRules(rules.Forward, rules.Reverse, tp, "mux append: aux leg")
		} else {
			rg.appendForwardLeg(rules.Forward, tp, "mux append: asymmetric forward-only leg")
		}

		// Send handshake on the new forward transport.
		packet := routing.MakeHandshakePacket(rules.Forward.NextRouteID(), rg.encrypt, muxHandshakeCaps())
		if err := rg.writePacket(context.Background(), tp, packet, rules.Forward.KeyRouteID()); err != nil {
			r.logger.WithError(err).Warn("Failed to send handshake on additional mux transport")
		}
	} else {
		// Forward not wanted — drop the forward rule from routing table.
		r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID()})
		nrg.rg.appendReverseLeg(rules.Reverse)
	}

	if !addRev {
		// Reverse not wanted — drop the reverse rule from routing table.
		r.rt.DelRules([]routing.RouteID{rules.Reverse.KeyRouteID()})
	}

	r.drainPendingToGroup(nrg, rules.Desc)

	r.logger.Debugf("Appended asymmetric mux route (fwd=%v rev=%v) to RouteGroup %s", addFwd, addRev, &rules.Desc)
	return nil
}

// drainPendingToGroup redelivers frames parked before an aux leg's rules were installed, or
// the leg never carries data.
func (r *router) drainPendingToGroup(nrg *NoiseRouteGroup, desc routing.RouteDescriptor) {
	for _, pp := range r.pending.take(desc) {
		if err := nrg.handlePacket(pp.pkt); err != nil {
			r.logger.WithError(err).Debug("Failed to re-dispatch parked packet after mux-leg append")
		}
	}
}

// drainPendingLegs appends aux legs buffered while the group was initializing, with the
// usual guards (#80).
func (r *router) drainPendingLegs(nrg *NoiseRouteGroup, desc routing.RouteDescriptor) {
	for _, pl := range r.pendingLegs.take(desc) {
		if err := r.appendRouteToGroup(nrg, pl.rules); err != nil {
			r.logger.WithError(err).Debugf("Failed to append buffered aux mux leg for %s", &desc)
		}
	}
}

// appendRouteToGroup adds an additional transport/rule pair to an existing
// mux-enabled NoiseRouteGroup. Used for establishing additional parallel routes.
func (r *router) appendRouteToGroup(nrg *NoiseRouteGroup, rules routing.EdgeRules) error {
	if err := r.SaveRoutingRules(rules.Forward, rules.Reverse); err != nil {
		return fmt.Errorf("SaveRoutingRules: %w", err)
	}

	// A refusal must drop the rules just saved, since neither the group nor the setup node will,
	// and they leak until keepalive GC.
	drop := func() {
		r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
	}

	nextTpID := rules.Forward.NextTransportID()
	tp := r.tm.Transport(nextTpID)
	if tp == nil {
		drop()
		return fmt.Errorf("transport %s not found for additional mux route", nextTpID)
	}

	// Reject DMSG transports, since shared opaque relays can loop traffic.
	if tp.Entry.Type == tptypes.DMSG {
		drop()
		return errors.New("refusing to append DMSG transport to mux route group")
	}
	nrg.rg.mu.Lock()
	for _, lg := range nrg.rg.legs {
		existing := lg.tp
		if existing == nil {
			continue
		}
		if existing.Entry.Type == tptypes.DMSG {
			nrg.rg.mu.Unlock()
			drop()
			return errors.New("refusing to mux: route group already contains a DMSG transport")
		}
		// Keep this an error (#3954). Answering ok makes the initiator add a leg whose rules are
		// dropped here, black-holing the group.
		if existing.Entry.ID == nextTpID {
			nrg.rg.mu.Unlock()
			drop()
			return fmt.Errorf("refusing to append mux leg over transport %s already in the group", nextTpID)
		}
	}
	nrg.rg.mu.Unlock()

	nrg.rg.appendRules(rules.Forward, rules.Reverse, tp, "mux append: aux leg")

	// Send handshake on the new transport to inform the remote side
	rg := nrg.rg
	packet := routing.MakeHandshakePacket(rules.Forward.NextRouteID(), rg.encrypt, muxHandshakeCaps())
	if err := rg.writePacket(context.Background(), tp, packet, rules.Forward.KeyRouteID()); err != nil {
		r.logger.WithError(err).Warn("Failed to send handshake on additional mux transport")
	}

	r.drainPendingToGroup(nrg, rules.Desc)

	r.logger.Debugf("Appended mux route via transport %s to RouteGroup %s", nextTpID, &rules.Desc)
	return nil
}

// AddMuxRouteByHops adds a leg over the caller's route. The path must start on our own
// transport not already in the group. Deeper checks are best-effort.
func (r *router) AddMuxRouteByHops(desc routing.RouteDescriptor, fwd, rev []routing.Hop) error {
	return r.addMuxRouteByHops(desc, fwd, rev, true)
}

// addMuxRouteByHops is AddMuxRouteByHops where addRev=false makes a forward-only leg, with
// the same gates.
func (r *router) addMuxRouteByHops(desc routing.RouteDescriptor, fwd, rev []routing.Hop, addRev bool) error {
	r.mx.Lock()
	nrg, ok := r.rgsNs[desc]
	r.mx.Unlock()
	if !ok {
		return fmt.Errorf("no active route group for %s", desc.String())
	}

	if nrg.rg.mux == nil {
		return errors.New("route group does not have mux enabled")
	}

	lPK := desc.DstPK()
	rPK := desc.SrcPK()
	log := r.scopedLog(desc.SrcPort())

	if len(fwd) == 0 || len(rev) == 0 {
		return errors.New("empty forward or reverse path")
	}
	if fwd[0].From != lPK {
		return fmt.Errorf("forward path must start at this visor (%s), got %s", lPK, fwd[0].From)
	}
	if fwd[len(fwd)-1].To != rPK {
		return fmt.Errorf("forward path must end at peer (%s), got %s", rPK, fwd[len(fwd)-1].To)
	}

	tpID := fwd[0].TpID
	tp := r.tm.Transport(tpID)
	if tp == nil {
		return fmt.Errorf("first-hop transport %s not found locally", tpID)
	}

	// Reject a first hop already used by a leg, which would defeat mux.
	nrg.rg.mu.Lock()
	for i, lg := range nrg.rg.legs {
		existing := lg.tp
		if existing != nil && existing.Entry.ID == tpID {
			nrg.rg.mu.Unlock()
			return fmt.Errorf("transport %s is already leg %d in this route group", tpID, i)
		}
	}
	nrg.rg.mu.Unlock()

	// Also reject if the destination already has rev[0]'s transport, so a doomed leg never
	// reaches the setup node.
	if remoteIDs := nrg.rg.remoteLegTransportIDs(); firstHopTransportExcluded(rev, remoteIDs) {
		return fmt.Errorf("reverse path leaves the destination over transport %s, which already carries one of its legs (the destination would refuse this leg)", rev[0].TpID)
	}

	// Enforce at this one chokepoint that paths do not loop and intermediates are disjoint,
	// for every caller.
	used := intermediatesOfRouteGroup(nrg, lPK, rPK)
	if !validMuxLeg(fwd, rev, lPK, rPK, used, used) {
		return errors.New("refusing mux leg: intra-route loop or intermediate overlap with an existing leg (mux legs must be fully disjoint and loop-free)")
	}

	// Reject same-LAN intermediates, which black-hole bulk data. `route calc` does not filter
	// them, so enforce it here.
	if lan := r.sameLANExcludedPKs(); len(lan) > 0 {
		lanSet := make(map[cipher.PubKey]struct{}, len(lan))
		for _, pk := range lan {
			lanSet[pk] = struct{}{}
		}
		for _, h := range fwd {
			if h.To == rPK {
				break // reached the destination; the remaining check is moot
			}
			if _, bad := lanSet[h.To]; bad {
				return fmt.Errorf("refusing mux leg: intermediate %s is a same-LAN peer (no path diversity; black-holes bulk data)", h.To)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	keepAlive := DefaultRouteKeepAlive
	forwardDesc := routing.NewRouteDescriptor(lPK, rPK, desc.DstPort(), desc.SrcPort())
	req := routing.BidirectionalRoute{
		Desc:      forwardDesc,
		KeepAlive: keepAlive,
		Forward:   fwd,
		Reverse:   rev,
	}

	rules, _, err := r.dialRouteGroup(ctx, log, req)
	if err != nil {
		nrg.rg.noteLegEvent(MuxEventLegAddFailed, "route setup failed: "+err.Error(), MuxByLocal, -1,
			nrg.rg.legCount(), tp, fwd)
		return fmt.Errorf("route setup failed: %w", err)
	}

	if err := r.appendRouteAsymmetric(nrg, rules, true, addRev); err != nil {
		nrg.rg.noteLegEvent(MuxEventLegAddFailed, "add failed: "+err.Error(), MuxByLocal, -1,
			nrg.rg.legCount(), tp, fwd)
		return fmt.Errorf("append route failed: %w", err)
	}

	// Record this leg's full forward route so the per-leg mux view can show
	// its whole path (all hops, full PKs, per-hop transport type).
	nrg.rg.recordLegRoute(fwd, rev)
	// The operator asked for this leg: make it carry traffic now rather than
	// wait in warm standby for a promotion that never comes without an engine.
	nrg.rg.activatePinnedLeg(tpID)

	r.logger.Infof("Added mux route via %d-hop path (first tp=%s) to route group %s", len(fwd), tpID, desc.String())
	return nil
}

// GrowMuxRoute adds disjoint legs until target or no path is left, returning the number
// added. A 0 minHops falls back to r.conf.MinHops.
func (r *router) GrowMuxRoute(desc routing.RouteDescriptor, target, minHops int) (int, error) {
	r.mx.Lock()
	nrg, ok := r.rgsNs[desc]
	r.mx.Unlock()
	if !ok {
		return 0, fmt.Errorf("no active route group for %s", desc.String())
	}
	if nrg.rg.mux == nil {
		return 0, errors.New("route group does not have mux enabled")
	}

	lPK := desc.DstPK() // this visor (entry point)
	rPK := desc.SrcPK() // peer
	log := r.scopedLog(desc.SrcPort())

	// Current leg count + first-hop transport IDs (so planning excludes
	// re-picking an existing first hop, which AddMuxRouteByHops rejects).
	nrg.rg.mu.Lock()
	current := 0
	excludeIDs := make([]uuid.UUID, 0, len(nrg.rg.legs))
	for _, lg := range nrg.rg.legs {
		tp := lg.tp
		if tp == nil {
			continue
		}
		current++
		excludeIDs = append(excludeIDs, tp.Entry.ID)
	}
	nrg.rg.mu.Unlock()

	// Exclude far-end transports from the reverse pick, since the destination refuses them.
	excludeRemoteIDs := nrg.rg.remoteLegTransportIDs()

	deficit := target - current
	if deficit <= 0 {
		return 0, nil
	}

	// Seed excludes with live intermediates and add each plan's so legs diverge.
	excludePKs := intermediatesOfRouteGroup(nrg, lPK, rPK)

	// leg.hops_match: ask the finder for the group's own length. MinHops is only
	// a floor, so the post-fetch gate below still refuses a longer plan.
	hopsTarget := nrg.rg.legHopsTarget()
	if hopsTarget > minHops {
		minHops = hopsTarget
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	const maxConsecutiveFailures = 2
	consecutiveFailures := 0
	added := 0
	for added < deficit {
		if ctx.Err() != nil {
			break
		}
		muxOpts := &DialOptions{
			MinForwardRts:             1,
			MaxForwardRts:             1,
			MinConsumeRts:             1,
			MaxConsumeRts:             1,
			Retries:                   1,
			MinHops:                   minHops,
			ExcludeTransportIDs:       excludeIDs,
			ExcludeRemoteTransportIDs: excludeRemoteIDs,
			ExcludeIntermediatePKs:    excludePKs,
			ExcludeDMSG:               true,
		}

		// Route-finder first, local calc as fallback, since the finder plans over all of TPD and
		// prefers stcpr and quic over webrtc.
		if hopsTarget == 1 {
			// A direct group grows with another direct transport, which the finder would not give.
			hop, ok := r.directHopExcluding(lPK, rPK, excludeIDs)
			if !ok {
				log.Debugf("GrowMuxRoute: no other direct transport for leg %d/%d (leg.hops_match)", current+added+1, target)
				break
			}
			fwd := []routing.Hop{hop}
			if err := r.AddMuxRouteByHops(desc, fwd, reverseHops(fwd)); err != nil {
				log.Debugf("GrowMuxRoute: direct leg %d/%d failed: %v", current+added+1, target, err)
				break
			}
			excludeIDs = append(excludeIDs, hop.TpID)
			added++
			continue
		}

		fwd, rev, err := r.fetchBestRoutes(ctx, log, lPK, rPK, muxOpts, r.conf.MinHops)
		if err != nil {
			fwd, rev, err = r.calculateLocalRoutes(ctx, log, lPK, rPK, muxOpts)
		}
		if err != nil {
			consecutiveFailures++
			log.Debugf("GrowMuxRoute: no disjoint path for leg %d/%d: %v", current+added+1, target, err)
			if consecutiveFailures >= maxConsecutiveFailures {
				break
			}
			continue
		}

		// Reject looping or overlapping candidates, claim their intermediates and retry.
		if !validMuxLeg(fwd, rev, lPK, rPK, excludePKs, excludePKs) {
			excludePKs = append(excludePKs, intermediatesOfHops(fwd, lPK, rPK)...)
			excludePKs = append(excludePKs, intermediatesOfHops(rev, rPK, lPK)...)
			consecutiveFailures++
			log.Debugf("GrowMuxRoute: candidate for leg %d/%d rejected — intra-route loop or intermediate overlap; re-requesting with strengthened excludes",
				current+added+1, target)
			if consecutiveFailures >= maxConsecutiveFailures {
				break
			}
			continue
		}

		if hopsTarget > 0 && len(fwd) != hopsTarget {
			excludePKs = append(excludePKs, intermediatesOfHops(fwd, lPK, rPK)...)
			consecutiveFailures++
			log.Debugf("GrowMuxRoute: candidate for leg %d/%d has %d hops, the group's legs have %d (leg.hops_match); re-requesting",
				current+added+1, target, len(fwd), hopsTarget)
			if consecutiveFailures >= maxConsecutiveFailures {
				break
			}
			continue
		}

		// Claim this path's intermediates regardless of add outcome, so
		// the next iteration diverges from it.
		excludePKs = append(excludePKs, intermediatesOfHops(fwd, lPK, rPK)...)
		excludePKs = append(excludePKs, intermediatesOfHops(rev, rPK, lPK)...)

		// Drop a reused first hop before the dial, which the finder does not exclude.
		if len(fwd) > 0 {
			dup := slices.Contains(excludeIDs, fwd[0].TpID)
			if dup {
				consecutiveFailures++
				log.Debugf("GrowMuxRoute: planned leg %d/%d reuses transport %s already in the group (finder ignores ExcludeTransportIDs); skipping before dial",
					current+added+1, target, fwd[0].TpID)
				if consecutiveFailures >= maxConsecutiveFailures {
					break
				}
				continue
			}
		}

		// The destination refuses a reverse over a transport it has, so skip before the setup-node
		// dial.
		if firstHopTransportExcluded(rev, excludeRemoteIDs) {
			consecutiveFailures++
			log.Debugf("GrowMuxRoute: planned leg %d/%d has a reverse leaving the destination over transport %s, which already carries one of its legs (it would be refused); skipping before dial",
				current+added+1, target, rev[0].TpID)
			if consecutiveFailures >= maxConsecutiveFailures {
				break
			}
			continue
		}

		if err := r.AddMuxRouteByHops(desc, fwd, rev); err != nil {
			consecutiveFailures++
			log.Debugf("GrowMuxRoute: add leg %d/%d failed: %v", current+added+1, target, err)
			if consecutiveFailures >= maxConsecutiveFailures {
				break
			}
			continue
		}
		excludeIDs = append(excludeIDs, fwd[0].TpID)
		if len(rev) > 0 {
			excludeRemoteIDs = append(excludeRemoteIDs, rev[0].TpID)
		}
		consecutiveFailures = 0
		added++
	}

	if added > 0 {
		log.Infof("GrowMuxRoute: added %d leg(s) to route group %s (now %d/%d total)",
			added, desc.String(), current+added, target)
	}
	return added, nil
}

// RemoveMuxRouteByTransport removes a specific transport's route from a mux group.
func (r *router) RemoveMuxRouteByTransport(desc routing.RouteDescriptor, tpID uuid.UUID) error {
	r.mx.Lock()
	nrg, ok := r.rgsNs[desc]
	r.mx.Unlock()
	if !ok {
		return fmt.Errorf("no active route group for %s", desc.String())
	}

	rg := nrg.rg
	rg.mu.Lock()
	defer rg.mu.Unlock()

	if len(rg.legs) <= 1 {
		return errors.New("cannot remove the last route from a route group")
	}

	// Find and remove the transport
	idx := -1
	for i, lg := range rg.legs {
		tp := lg.tp
		if tp != nil && tp.Entry.ID == tpID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("transport %s not found in route group", tpID)
	}
	// Removing leg 0 is allowed. The next leg takes over, since readers use rg.legs[0].tp live.
	// Only the last leg is protected.

	// Tell the far end to retire the leg (CloseLegRetired), or it keeps striping onto it.
	// Fire-and-forget so it never blocks under rg.mu.
	if rg.legs[idx].fwd != nil && rg.legs[idx].tp != nil {
		retireTp := rg.legs[idx].tp
		retireRule := rg.legs[idx].fwd
		retire := routing.MakeClosePacket(retireRule.NextRouteID(), routing.CloseLegRetired)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), closeRoutineTimeout)
			defer cancel()
			if err := rg.writePacket(ctx, retireTp, retire, retireRule.KeyRouteID()); err != nil {
				rg.logger.WithError(err).Debugf("leg-retire signal to remote failed for tp %s", tpID)
			}
		}()
	}

	// Collect rule IDs to delete
	var deadRuleIDs []routing.RouteID
	if rg.legs[idx].fwd != nil {
		deadRuleIDs = append(deadRuleIDs, rg.legs[idx].fwd.KeyRouteID())
	}
	if rg.legs[idx].rvs != nil {
		deadRuleIDs = append(deadRuleIDs, rg.legs[idx].rvs.KeyRouteID())
	}

	// Remove from slices
	removedTp, removedHops := rg.legs[idx].tp, rg.legs[idx].hops
	rg.legs = append(rg.legs[:idx], rg.legs[idx+1:]...)

	// Clean up rules
	if len(deadRuleIDs) > 0 {
		rg.rt.DelRules(deadRuleIDs)
	}

	// Compact the per-leg counter/readiness arrays in lockstep with the
	// legs compaction above, then rebuild the selector.
	if rg.mux != nil {
		rg.compactMuxLocked(idx)
		rg.mux.rebuildWeights(rg.legs)
	}

	rg.forgetLeg(tpID)
	rg.noteLegEvent(MuxEventLegRemoved, "operator: mux remove", MuxByOperator, idx, len(rg.legs), removedTp,
		removedHops)
	if idx == 0 {
		rg.noteMuxEvent(MuxEvent{Event: MuxEventPrimaryRehome, By: MuxByOperator, LegIndex: 0, Legs: len(rg.legs),
			Reason: "operator removed the primary leg"})
	}

	r.logger.Infof("Removed mux route via transport %s from route group %s", tpID, desc.String())
	return nil
}
