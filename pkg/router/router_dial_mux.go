// Package router pkg/router/router_dial_mux.go c2-net-routing
package router

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// initialForegroundMux bounds legs set up synchronously at dial, to avoid a setup-node
// storm. Self-heal fills the rest in the background.
const initialForegroundMux = 16

func (r *router) establishMuxRoutes(
	ctx context.Context,
	nrg *NoiseRouteGroup,
	opts *DialOptions,
	forwardDesc routing.RouteDescriptor,
	primaryTpID uuid.UUID,
) {
	log := r.scopedLogForOpts(opts, forwardDesc.SrcPort())
	fwdCount := 1
	revCount := 1
	if opts != nil {
		if eff := opts.EffectiveMuxRoutes(true); eff > 1 {
			fwdCount = eff
		}
		if eff := opts.EffectiveMuxRoutes(false); eff > 1 {
			revCount = eff
		}
	}
	maxCount := max(revCount, fwdCount)
	// Cap the initial dial's legs, or hundreds at once storm the setup node. The background
	// self-heal fills the rest.
	if fg := DialForegroundMux(); maxCount > fg {
		maxCount = fg
	}
	maxCount = nrg.rg.selfHealDegree(maxCount)
	if maxCount <= 1 || nrg.rg.mux == nil {
		return
	}

	// Do not mux when the primary has a DMSG hop, since data could loop through the same dmsg
	// server.
	nrg.rg.mu.Lock()
	for _, lg := range nrg.rg.legs {
		tp := lg.tp
		if tp != nil && tp.Entry.Type == tptypes.DMSG {
			nrg.rg.mu.Unlock()
			log.Debug("Skipping mux setup: primary route contains a DMSG transport")
			return
		}
	}
	nrg.rg.mu.Unlock()

	lPK := forwardDesc.SrcPK()
	rPK := forwardDesc.DstPK()
	excludeIDs := []uuid.UUID{primaryTpID}

	// Track leg hosts, since two relays on one machine fail together.
	usedHosts := make(map[string]bool)
	for _, id := range excludeIDs {
		if h := r.transportHost(id); h != "" {
			usedHosts[h] = true
		}
	}
	// sameHostSkips bounds that preference: after maxSameHostSkips retries of a
	// slot a same-host leg is taken, because it still beats no second leg.
	const maxSameHostSkips = 3
	sameHostSkips := 0

	// The destination refuses a leg over its existing transports, so accumulate Reverse[0] of
	// each plan (ExcludeRemoteTransportIDs).
	excludeRemoteIDs := nrg.rg.remoteLegTransportIDs()

	// Aux routes must use intermediates disjoint from all earlier ones. Seed with the primary's.
	excludePKs := intermediatesOfRouteGroup(nrg, lPK, rPK)

	// Exclude same-LAN peers as aux intermediates, since they add no diversity yet rank first.
	// The primary may still use one.
	excludePKs = appendUniquePKs(excludePKs, r.sameLANExcludedPKs())

	// Thread MinHops (and per direction) and AppName to aux routes, or they take the direct
	// transport.
	parentMinHops := 0
	parentFwdMinHops := 0
	parentRevMinHops := 0
	parentAppName := ""
	if opts != nil {
		parentMinHops = opts.MinHops
		parentFwdMinHops = opts.ForwardMinHops
		parentRevMinHops = opts.ReverseMinHops
		parentAppName = opts.AppName
	}
	parentFwdMinHops = nrg.rg.legForwardMinHops(parentFwdMinHops, parentMinHops, r.conf.MinHops)

	// Cap consecutive planning failures, high enough to ride out transient oracle errors.
	const maxConsecutiveMuxFailures = 5

	// Phase 1 plans serially so excludes propagate and legs stay disjoint. Phase 2 dials in
	// parallel.
	type muxAuxPlan struct {
		slot   int
		req    routing.BidirectionalRoute
		addFwd bool
		addRev bool
	}
	var plans []muxAuxPlan
	consecutiveFailures := 0

	for i := 1; i < maxCount; i++ {
		addFwd := i < fwdCount
		addRev := i < revCount
		if !addFwd && !addRev {
			continue
		}

		muxOpts := &DialOptions{
			MinForwardRts:             1,
			MaxForwardRts:             1,
			MinConsumeRts:             1,
			MaxConsumeRts:             1,
			Retries:                   1,
			MinHops:                   parentMinHops,
			ForwardMinHops:            parentFwdMinHops,
			ReverseMinHops:            parentRevMinHops,
			AppName:                   parentAppName,
			ExcludeTransportIDs:       excludeIDs,
			ExcludeRemoteTransportIDs: excludeRemoteIDs,
			ExcludeIntermediatePKs:    excludePKs,
			ExcludeDMSG:               true,
		}

		// Plan via route-finder first, since local calc sees only our transports (webrtc behind
		// NAT). Local calc is the fallback.
		muxFwd, muxRev, err := r.fetchBestRoutes(ctx, log, lPK, rPK, muxOpts, r.conf.MinHops)
		if err != nil {
			log.Debugf("Mux route %d/%d: route-finder no disjoint path: %v — trying local-calc fallback",
				i+1, maxCount, err)
			lcFwd, lcRev, lcErr := r.calculateLocalRoutes(ctx, log, lPK, rPK, muxOpts)
			if lcErr != nil {
				log.Debugf("Mux route %d/%d: local-calc fallback also failed: %v", i+1, maxCount, lcErr)
				consecutiveFailures++
				if consecutiveFailures >= maxConsecutiveMuxFailures {
					log.Debugf("Mux route planning: %d consecutive failures; giving up on remaining %d aux slots",
						consecutiveFailures, maxCount-1-i)
					break
				}
				continue
			}
			muxFwd, muxRev = lcFwd, lcRev
		}
		consecutiveFailures = 0

		// Reject overlapping or looping candidates before the setup-node dial and claim their
		// intermediates.
		if !validMuxLeg(muxFwd, muxRev, lPK, rPK, excludePKs, excludePKs) {
			log.Debugf("Mux route %d/%d: candidate rejected — intra-route loop or intermediate overlap with an existing leg; skipping",
				i+1, maxCount)
			excludePKs = append(excludePKs, intermediatesOfHops(muxFwd, lPK, rPK)...)
			excludePKs = append(excludePKs, intermediatesOfHops(muxRev, rPK, lPK)...)
			continue
		}
		if !nrg.rg.legHopsMatch(muxFwd) {
			log.Debugf("Mux route %d/%d: candidate has %d hops, the group's legs have %d (leg.hops_match); skipping",
				i+1, maxCount, len(muxFwd), nrg.rg.legHopsTarget())
			excludePKs = append(excludePKs, intermediatesOfHops(muxFwd, lPK, rPK)...)
			continue
		}

		// A first hop on an already-used host is not independent, so retry this slot a few times.
		if h := r.firstHopHost(muxFwd); h != "" && usedHosts[h] && sameHostSkips < maxSameHostSkips {
			sameHostSkips++
			log.Debugf("Mux route %d/%d: candidate leaves for host %s, which already carries a leg of this group; trying another host (%d/%d)",
				i+1, maxCount, h, sameHostSkips, maxSameHostSkips)
			excludePKs = append(excludePKs, intermediatesOfHops(muxFwd, lPK, rPK)...)
			i--
			continue
		}

		// The finder ignores ExcludeTransportIDs, so drop reused first hops before dialing, or the
		// far end is half-provisioned and the noise stream hangs.
		if len(muxFwd) > 0 {
			dup := slices.Contains(excludeIDs, muxFwd[0].TpID)
			if dup {
				log.Debugf("Mux route %d/%d: planned leg reuses transport %s already in the group (route-finder fallback); skipping to avoid a half-provisioned group",
					i+1, maxCount, muxFwd[0].TpID)
				continue
			}
			// Reserve this leg's first-hop transport so later plans (and the
			// local-calc exclude set) diverge from it too.
			excludeIDs = append(excludeIDs, muxFwd[0].TpID)
			if h := r.transportHost(muxFwd[0].TpID); h != "" {
				usedHosts[h] = true
			}
		}

		// The destination refuses a reverse over a transport already in its group, so drop such
		// plans before the dial.
		if firstHopTransportExcluded(muxRev, excludeRemoteIDs) {
			log.Debugf("Mux route %d/%d: planned leg's reverse leaves the destination over transport %s, which already carries one of its legs (it would be refused); skipping before dial",
				i+1, maxCount, muxRev[0].TpID)
			continue
		}
		if len(muxRev) > 0 {
			excludeRemoteIDs = append(excludeRemoteIDs, muxRev[0].TpID)
		}

		muxKeepAlive := DefaultRouteKeepAlive
		if opts != nil && opts.KeepAlive > 0 {
			muxKeepAlive = opts.KeepAlive
		}
		plans = append(plans, muxAuxPlan{
			slot: i + 1,
			req: routing.BidirectionalRoute{
				Desc:      forwardDesc,
				KeepAlive: muxKeepAlive,
				Forward:   muxFwd,
				Reverse:   muxRev,
			},
			addFwd: addFwd,
			addRev: addRev,
		})

		// Claim intermediates at plan time, so a failed dial does not let survivors share them.
		if addFwd {
			excludePKs = append(excludePKs, intermediatesOfHops(muxFwd, lPK, rPK)...)
		}
		if addRev {
			excludePKs = append(excludePKs, intermediatesOfHops(muxRev, rPK, lPK)...)
		}
	}

	if len(plans) == 0 {
		return
	}

	// Phase 2 dials all aux routes in parallel. Appends are safe under rg.mu.
	var wg sync.WaitGroup
	for _, p := range plans {
		wg.Add(1)
		go func(p muxAuxPlan) {
			defer wg.Done()
			muxRules, _, err := r.dialRouteGroup(ctx, log, p.req)
			if err != nil {
				log.Debugf("Mux route %d/%d: parallel setup failed: %v", p.slot, maxCount, err)
				return
			}
			if err := r.appendRouteAsymmetric(nrg, muxRules, p.addFwd, p.addRev); err != nil {
				log.Debugf("Mux route %d/%d: append failed (addFwd=%v addRev=%v): %v",
					p.slot, maxCount, p.addFwd, p.addRev, err)
				return
			}
			// Record the full forward route so the mux view does not show the first intermediate as the
			// exit. Only if addFwd.
			if p.addFwd {
				nrg.rg.recordLegRoute(p.req.Forward, p.req.Reverse)
			}
			log.Infof("Mux route %d/%d established (fwd=%v rev=%v) via tp %s",
				p.slot, maxCount, p.addFwd, p.addRev, muxRules.Forward.NextTransportID())
		}(p)
	}
	wg.Wait()
}

// addOneAuxForwardLeg dials one extra leg for rotation, disjoint from the group and
// extraExcludePKs. Failure is not fatal.
func (r *router) addOneAuxForwardLeg(ctx context.Context, nrg *NoiseRouteGroup, opts *DialOptions, forwardDesc routing.RouteDescriptor, extraExcludePKs []cipher.PubKey) error {
	return r.addOneAuxLeg(ctx, nrg, opts, forwardDesc, extraExcludePKs, true)
}

// warmPlanOfGroupLength returns the warm pool's best plan of the group's leg length
// (leg.hops_match), trying a few other first hops.
func (r *router) warmPlanOfGroupLength(rg *RouteGroup, dst cipher.PubKey, minHops uint16, excludeIDs, excludeRemoteIDs []uuid.UUID, excludePKs []cipher.PubKey) (fwd, rev []routing.Hop, source string, ok bool) {
	skip := slices.Clone(excludeIDs)
	for range 4 {
		fwd, rev, source, ok = r.warmRoutes.bestPlanSourced(dst, minHops, skip, excludeRemoteIDs, excludePKs)
		if !ok || rg.legHopsMatch(fwd) {
			return fwd, rev, source, ok
		}
		skip = append(skip, fwd[0].TpID)
	}
	return nil, nil, "", false
}

// legForwardMinHops returns a ForwardMinHops raised to the group's leg length, as
// leg.hops_match requires.
func (rg *RouteGroup) legForwardMinHops(fwdMin, minHops int, visorMin uint16) int {
	eff := fwdMin
	if eff == 0 {
		eff = minHops
	}
	if eff == 0 {
		eff = int(visorMin)
	}
	if target := rg.legHopsTarget(); target > eff {
		return target
	}
	return fwdMin
}

func (r *router) addOneAuxSendLeg(ctx context.Context, nrg *NoiseRouteGroup, opts *DialOptions, forwardDesc routing.RouteDescriptor, extraExcludePKs []cipher.PubKey) error {
	return r.addOneAuxLeg(ctx, nrg, opts, forwardDesc, extraExcludePKs, false)
}

// addOneAuxLeg is the shared implementation behind addOneAuxForwardLeg
// (addRev=true, full-duplex) and addOneAuxSendLeg (addRev=false, forward-only).
func (r *router) addOneAuxLeg(ctx context.Context, nrg *NoiseRouteGroup, opts *DialOptions, forwardDesc routing.RouteDescriptor, extraExcludePKs []cipher.PubKey, addRev bool) error {
	if nrg == nil || nrg.rg == nil {
		return fmt.Errorf("route group nil")
	}
	log := r.scopedLogForOpts(opts, forwardDesc.SrcPort())
	lPK := forwardDesc.SrcPK()
	rPK := forwardDesc.DstPK()

	// Exclude group intermediates, policy excludes and same-LAN peers.
	excludePKs := intermediatesOfRouteGroup(nrg, lPK, rPK)
	excludePKs = append(excludePKs, extraExcludePKs...)
	excludePKs = appendUniquePKs(excludePKs, r.sameLANExcludedPKs())

	// Existing tp IDs to exclude (prevents picking the same
	// transports the route group already uses).
	nrg.rg.mu.Lock()
	excludeIDs := make([]uuid.UUID, 0, len(nrg.rg.legs))
	for _, lg := range nrg.rg.legs {
		tp := lg.tp
		if tp != nil {
			excludeIDs = append(excludeIDs, tp.Entry.ID)
		}
	}
	nrg.rg.mu.Unlock()

	// Exclude the far-end transports from the reverse pick, since the destination refuses them.
	excludeRemoteIDs := nrg.rg.remoteLegTransportIDs()

	parentMinHops := 0
	parentFwdMinHops := 0
	parentAppName := ""
	if opts != nil {
		parentMinHops = opts.MinHops
		parentFwdMinHops = opts.ForwardMinHops
		parentAppName = opts.AppName
	}
	parentFwdMinHops = nrg.rg.legForwardMinHops(parentFwdMinHops, parentMinHops, r.conf.MinHops)

	muxOpts := &DialOptions{
		MinForwardRts:             1,
		MaxForwardRts:             1,
		MinConsumeRts:             1,
		MaxConsumeRts:             1,
		Retries:                   1,
		MinHops:                   parentMinHops,
		ForwardMinHops:            parentFwdMinHops,
		AppName:                   parentAppName,
		ExcludeTransportIDs:       excludeIDs,
		ExcludeRemoteTransportIDs: excludeRemoteIDs,
		ExcludeIntermediatePKs:    excludePKs,
		ExcludeDMSG:               true,
	}

	// Try the warm plan cache before the route-finder. Plans still pass the same checks
	// (docs/design/shared-warm-route-pool.md).
	keyMinHops := r.conf.MinHops
	if e := muxOpts.EffectiveMinHops(true); e > 0 {
		keyMinHops = uint16(e) //nolint:gosec
	}
	// Seed the cache with standby sibling tunnels' routes first (pool_legs.go).
	r.seedPoolPlans(nrg.rg.desc, keyMinHops)
	var muxFwd, muxRev []routing.Hop
	if nrg.rg.legHopsTarget() == 1 {
		// A direct group grows only by another direct transport to the exit
		// (leg.hops_match). Asking the route finder yields chains it refuses.
		hop, ok := r.directHopExcluding(lPK, rPK, excludeIDs)
		if !ok {
			return errors.New("rotation add-leg: no other direct transport to the exit for a direct group (leg.hops_match)")
		}
		muxFwd = []routing.Hop{hop}
		muxRev = reverseHops(muxFwd)
	} else if cf, cr, source, ok := r.warmPlanOfGroupLength(nrg.rg, rPK, keyMinHops, excludeIDs, excludeRemoteIDs, excludePKs); ok {
		muxFwd, muxRev = cf, cr
		log.WithField("first_tp", func() string {
			if len(cf) > 0 {
				return cf[0].TpID.String()
			}
			return ""
		}()).WithField("plan_source", planSource(source)).
			Debug("Mux add-leg: served disjoint plan from shared warm-route pool (skipped route-finder)")
		if source != "" {
			nrg.rg.noteMuxEvent(MuxEvent{
				Event: MuxEventDialDecision, By: MuxByLocal, LegIndex: -1, Legs: nrg.rg.legCount(),
				TpID: cf[0].TpID, Reason: source + "; grown without a route-finder call",
			})
		}
	} else {
		// Plan via route-finder first as in establishMuxRoutes, or legs collapse to a webrtc first
		// hop.
		fFwd, fRev, err := r.fetchBestRoutes(ctx, log, lPK, rPK, muxOpts, r.conf.MinHops)
		if err != nil {
			lcFwd, lcRev, lcErr := r.calculateLocalRoutes(ctx, log, lPK, rPK, muxOpts)
			if lcErr != nil {
				return fmt.Errorf("rotation add-leg: no route found (route-finder=%v, local-calc=%v)", err, lcErr)
			}
			fFwd, fRev = lcFwd, lcRev
		}
		muxFwd, muxRev = fFwd, fRev
		// Populate the shared pool so the NEXT group/leg to this exit reuses this
		// freshly-discovered disjoint plan instead of re-querying the finder.
		r.warmRoutes.put(rPK, keyMinHops, muxFwd, muxRev)
	}

	// The leg must be loop-free and disjoint. Skip otherwise and retry next tick.
	if !validMuxLeg(muxFwd, muxRev, lPK, rPK, excludePKs, excludePKs) {
		return errors.New("rotation add-leg: planned leg violates mux invariants (intra-route loop or intermediate overlap with an existing leg)")
	}
	if !nrg.rg.legHopsMatch(muxFwd) {
		return fmt.Errorf("rotation add-leg: planned leg has %d hops, the group's legs have %d (leg.hops_match)",
			len(muxFwd), nrg.rg.legHopsTarget())
	}

	// The finder ignores ExcludeTransportIDs, so drop reused first hops before wasting a
	// setup-node round trip.
	if len(muxFwd) > 0 {
		if slices.Contains(excludeIDs, muxFwd[0].TpID) {
			return fmt.Errorf("rotation add-leg: planned leg reuses transport %s already in the group (finder ignores ExcludeTransportIDs); skipping before dial", muxFwd[0].TpID)
		}
	}

	// The destination refuses a reverse over an existing leg's transport, so skip before the
	// setup-node dial.
	if firstHopTransportExcluded(muxRev, excludeRemoteIDs) {
		return fmt.Errorf("rotation add-leg: planned leg's reverse leaves the destination over transport %s, which already carries one of its legs (it would be refused); skipping before dial", muxRev[0].TpID)
	}

	muxKeepAlive := DefaultRouteKeepAlive
	if opts != nil && opts.KeepAlive > 0 {
		muxKeepAlive = opts.KeepAlive
	}
	req := routing.BidirectionalRoute{
		Desc:      forwardDesc,
		KeepAlive: muxKeepAlive,
		Forward:   muxFwd,
		Reverse:   muxRev,
	}
	muxRules, _, err := r.dialRouteGroup(ctx, log, req)
	if err != nil {
		return fmt.Errorf("rotation add-leg: setup-node dial: %w", err)
	}
	// Keep the reverse rule, or the far end's download onto this leg black-holes and stalls the
	// primary. Only upload widen uses addRev=false.
	if err := r.appendRouteAsymmetric(nrg, muxRules, true, addRev); err != nil {
		return fmt.Errorf("rotation add-leg: append: %w", err)
	}
	// Record the full forward route so the mux view does not show an intermediate as the exit.
	nrg.rg.recordLegRoute(muxFwd, muxRev)
	log.Infof("Rotation aux leg established (addRev=%v) via tp %s", addRev, muxRules.Forward.NextTransportID())
	return nil
}

// validMuxLeg requires loop-free paths with intermediates disjoint from usedFwd and usedRev,
// since finder fallbacks can overlap.
func validMuxLeg(fwd, rev []routing.Hop, src, dst cipher.PubKey, usedFwd, usedRev []cipher.PubKey) bool {
	if hasLoop(fwd) || hasLoop(rev) {
		return false
	}
	if !disjointFrom(routeIntermediates(fwd, src, dst), usedFwd) {
		return false
	}
	return disjointFrom(routeIntermediates(rev, dst, src), usedRev)
}

// transportHost is the host a local transport leaves this visor for (its
// remote IP, or the hostname a browser carrier dialed), "" when unknown.
func (r *router) transportHost(id uuid.UUID) string {
	if r.tm == nil {
		return ""
	}
	if tp := r.tm.Transport(id); tp != nil {
		return tp.RemoteIP()
	}
	return ""
}

// firstHopHost is transportHost of a planned route's first hop.
func (r *router) firstHopHost(hops []routing.Hop) string {
	if len(hops) == 0 {
		return ""
	}
	return r.transportHost(hops[0].TpID)
}
