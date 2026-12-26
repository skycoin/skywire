// Package router pkg/router/router_dial_select.go c2-net-routing
package router

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

func (r *router) fetchBestRoutes(ctx context.Context, log *logging.Logger, src, dst cipher.PubKey, opts *DialOptions, baseMinHops uint16) (fwd, rev []routing.Hop, err error) {
	if log == nil {
		log = r.logger
	}
	if opts == nil {
		opts = DefaultDialOptions() // nolint
	}
	r.routeSource.requests.Add(1)

	// Check if force local routes is enabled
	forceLocal := r.forceLocalRoutes.Load()

	if forceLocal {
		log.Info("Calculating route locally (--local-route enabled)")
		opts.note("force-local")
		calcStart := time.Now()
		localFwd, localRev, localErr := r.calculateLocalRoutes(ctx, log, src, dst, opts)
		calcTime := time.Since(calcStart)
		r.lastRouteCalcTime.Store(int64(calcTime))
		if localErr == nil {
			log.Infof("Local route calculated in %v: Forward=%v, Reverse=%v", calcTime, localFwd, localRev)
		}
		return localFwd, localRev, localErr
	}

	// Try the RSN-oracle 2-hop path first, without TPD or finder, if min-hops allows. Skip it for
	// direct dials, or it overrides --direct.
	directDial := opts != nil && (opts.EnsureDirectTransport || opts.UseExistingTpOnly)

	// A held direct transport needs no finder or oracle. Otherwise, or on a taken first hop,
	// fall through, as one may still be creating (#4552).
	if src != dst && baseMinHops == 1 && opts.EffectiveMinHops(true) <= 1 && opts.EffectiveMinHops(false) <= 1 {
		if hop, ok := r.directHop(src, dst); ok {
			fwd := []routing.Hop{hop}
			if opts != nil && opts.DiversifyTransports && r.firstHopExcluded(fwd, opts) {
				opts.note("direct hop %s is held by a sibling; looking further", hop.TpID.String()[:8])
			} else {
				log.WithField("transport", hop.TpID).
					Debug("1-hop route over the existing transport; skipping the route finder")
				r.routeSource.directHops.Add(1)
				if opts != nil {
					opts.note("direct-hop %s", hop.TpID.String()[:8])
				}
				return fwd, reverseHops(fwd), nil
			}
		}
	}
	if src != dst && !directDial {
		hi := baseMinHops
		if e := opts.EffectiveMinHops(true); uint16(e) > hi { //nolint:gosec
			hi = uint16(e) //nolint:gosec
		}
		if e := opts.EffectiveMinHops(false); uint16(e) > hi { //nolint:gosec
			hi = uint16(e) //nolint:gosec
		}
		if hi <= 2 {
			oFwd, oRev, oErr := r.oracle2HopRoutes(ctx, log, src, dst, opts)
			if !errors.Is(oErr, errRSNOracleInert) {
				r.routeSource.oracleAttempts.Add(1)
			}
			if oErr == nil {
				// The oracle ignores diversify exclusions, so keep its answer only if it leaves over a free
				// transport.
				if opts.DiversifyTransports && r.firstHopExcluded(oFwd, opts) {
					opts.note("oracle: path leaves over an excluded first hop; falling through")
				} else {
					if opts.DiversifyTransports {
						opts.note("oracle: path over a free first hop")
					}
					r.routeSource.oracleRoutes.Add(1)
					return oFwd, oRev, nil
				}
			} else if !errors.Is(oErr, errRSNOracleInert) {
				log.WithError(oErr).Debug("RSN-oracle 2-hop path missed; falling through to route finder")
			}
		}
		// One ring further out: the neighbors' own lists give the middle edge.
		if hi <= 3 && (r.conf.MaxHops == 0 || r.conf.MaxHops >= 3) {
			if lFwd, lRev, lErr := r.listRoutes3Hop(ctx, log, src, dst, opts); lErr == nil {
				return lFwd, lRev, nil
			} else if !errors.Is(lErr, errListRoutesInert) {
				log.WithError(lErr).Debug("3-hop route from transport lists missed; falling through to route finder")
			}
		}
	}

	retries := opts.Retries

	log.Debugf("Requesting new routes from %s to %s", src, dst)

	timer := time.NewTimer(retryDuration)
	defer timer.Stop()

	forward := [2]cipher.PubKey{src, dst}
	backward := [2]cipher.PubKey{dst, src}

fetchRoutesAgain:
	// Check context before making network calls
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("context canceled before route fetch: %w", err)
	}

	// Per-call and per-direction MinHops override the global. Differing directions need two
	// finder queries.
	fwdEff := opts.EffectiveMinHops(true)
	revEff := opts.EffectiveMinHops(false)
	fwdMinHops := baseMinHops
	revMinHops := baseMinHops
	if fwdEff > 0 {
		fwdMinHops = uint16(fwdEff) //nolint:gosec // bounded by caller; CLI flag values are small
	}
	if revEff > 0 {
		revMinHops = uint16(revEff) //nolint:gosec // bounded by caller; CLI flag values are small
	}

	// Ask for the mux degree plus headroom, or the finder's default of 3 starves the mux.
	fwdNum := findRouteNumFor(opts.EffectiveMuxRoutes(true), opts)
	revNum := findRouteNumFor(opts.EffectiveMuxRoutes(false), opts)

	// For destinations whose graph we hold (attached visors), route locally first.
	if r.conf.PreferLocalRouteTo != nil && r.conf.PreferLocalRouteTo(dst) {
		localFwd, localRev, localErr := r.calculateLocalRoutes(ctx, log, src, dst, opts)
		if localErr == nil {
			r.routeSource.localAttached.Add(1)
			log.Infof("Local route from attached graph: Forward=%v, Reverse=%v", localFwd, localRev)
			return localFwd, localRev, nil
		}
		log.WithError(localErr).Debug("Attached-graph local route failed; asking the route finder")
	}

	r.routeSource.rfQueries.Add(1)
	var paths map[routing.PathEdges][][]routing.Hop
	if fwdMinHops == revMinHops {
		// One query covers both directions, so request the larger mux degree.
		num := max(revNum, fwdNum)
		paths, err = r.conf.RouteFinder.FindRoutes(ctx, []routing.PathEdges{forward, backward},
			&rfclient.RouteOptions{MinHops: fwdMinHops, MaxHops: r.conf.MaxHops, NumRoutes: num})
	} else {
		// Asymmetric: two queries with different MinHops per direction.
		// Merge their results into a single map keyed by PathEdges.
		var fwdPaths, revPaths map[routing.PathEdges][][]routing.Hop
		fwdPaths, err = r.conf.RouteFinder.FindRoutes(ctx, []routing.PathEdges{forward},
			&rfclient.RouteOptions{MinHops: fwdMinHops, MaxHops: r.conf.MaxHops, NumRoutes: fwdNum})
		if err == nil {
			revPaths, err = r.conf.RouteFinder.FindRoutes(ctx, []routing.PathEdges{backward},
				&rfclient.RouteOptions{MinHops: revMinHops, MaxHops: r.conf.MaxHops, NumRoutes: revNum})
		}
		if err == nil {
			paths = make(map[routing.PathEdges][][]routing.Hop, 2)
			maps.Copy(paths, fwdPaths)
			maps.Copy(paths, revPaths)
		}
	}

	if err == nil {
		opts.note("finder: %d forward candidate(s), first hops [%s]", len(paths[forward]), firstHopsOf(paths[forward]))
	}
	if err == rfclient.ErrTransportNotFound {
		// Try local route calculation - may find a local transport that's not yet in TPD
		log.Info("Route finder returned transport not found, attempting local route calculation...")
		opts.note("finder: transport not found; local calc")
		localFwd, localRev, localErr := r.calculateLocalRoutes(ctx, log, src, dst, opts)
		if localErr == nil {
			r.routeSource.localFallback.Add(1)
			log.Infof("Local route calculation succeeded: Forward=%v, Reverse=%v", localFwd, localRev)
			return localFwd, localRev, nil
		}
		log.WithError(localErr).Debug("Local route calculation also failed")
		return nil, nil, err
	}
	// simple retries condition
	if err != nil && retries == 0 {
		// Try local route calculation as fallback before giving up
		log.Info("Route finder exhausted retries, attempting local route calculation...")
		localFwd, localRev, localErr := r.calculateLocalRoutes(ctx, log, src, dst, opts)
		if localErr == nil {
			r.routeSource.localFallback.Add(1)
			log.Infof("Local route calculation succeeded: Forward=%v, Reverse=%v", localFwd, localRev)
			return localFwd, localRev, nil
		}
		log.WithError(localErr).Warn("Local route calculation also failed")
		err := noRouteErr(fwdMinHops, revMinHops, dst)
		log.Error(err.Error())
		return nil, nil, err
	}
	if retries > 0 {
		retries--
	}

	if err != nil {
		// A canceled context means the error is fallout, so return without a local calc.
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		select {
		case <-timer.C:
			// Try local route calculation as fallback
			log.Info("Route finder timed out, attempting local route calculation...")
			localFwd, localRev, localErr := r.calculateLocalRoutes(ctx, log, src, dst, opts)
			if localErr == nil {
				r.routeSource.localFallback.Add(1)
				log.Infof("Local route calculation succeeded: Forward=%v, Reverse=%v", localFwd, localRev)
				return localFwd, localRev, nil
			}
			log.WithError(localErr).Warn("Local route calculation also failed")
			return nil, nil, err
		default:
			time.Sleep(retryInterval)
			goto fetchRoutesAgain
		}
	}

	log.Debugf("Found routes Forward: %s. Reverse %s", paths[forward], paths[backward])

	// Filter by exclusions and rank by latency here, since the finder does not. One lookup pass
	// serves rank and DMSG filter, sparing TPD's rate limit.
	latencyFor, typeFor, throughputFor := r.buildHopLookups(ctx, paths[forward], paths[backward])

	// Drop multihop candidates with a DMSG hop, whose relay traffic cannot be observed.
	// Single-hop DMSG stays.
	if filtered := rejectDMSGMultihop(paths[forward], typeFor); len(filtered) != len(paths[forward]) {
		log.Debugf("rejected %d DMSG-multihop forward candidate(s)", len(paths[forward])-len(filtered))
		paths[forward] = filtered
	}
	if filtered := rejectDMSGMultihop(paths[backward], typeFor); len(filtered) != len(paths[backward]) {
		log.Debugf("rejected %d DMSG-multihop reverse candidate(s)", len(paths[backward])-len(filtered))
		paths[backward] = filtered
	}

	// Operator's hard exclusion (routing.route_exclude_transport_types) removes excluded-type
	// routes entirely. Empty by default.
	if len(r.conf.ExcludeTransportTypes) > 0 {
		if filtered := rejectExcludedTypes(paths[forward], typeFor, r.conf.ExcludeTransportTypes); len(filtered) != len(paths[forward]) {
			log.Debugf("excluded %d forward candidate(s) by transport type %v", len(paths[forward])-len(filtered), r.conf.ExcludeTransportTypes)
			paths[forward] = filtered
		}
		if filtered := rejectExcludedTypes(paths[backward], typeFor, r.conf.ExcludeTransportTypes); len(filtered) != len(paths[backward]) {
			log.Debugf("excluded %d reverse candidate(s) by transport type %v", len(paths[backward])-len(filtered), r.conf.ExcludeTransportTypes)
			paths[backward] = filtered
		}
	}

	// Diversify: keep candidates off siblings' first hops, else try local BFS. A shared path is
	// the last resort and is logged.
	if opts.DiversifyTransports && len(opts.ExcludeTransportIDs) > 0 {
		if disjoint := r.freeFirstHops(paths[forward], opts); len(disjoint) > 0 {
			if len(disjoint) != len(paths[forward]) {
				log.Debugf("diversify: %d/%d forward candidate(s) leave over a disjoint first-hop transport; preferring those",
					len(disjoint), len(paths[forward]))
			}
			opts.note("finder: %d/%d candidate(s) leave over a free first hop", len(disjoint), len(paths[forward]))
			// Order free first hops by measured latency before picking, since unused is not good.
			paths[forward] = r.rankFreeFirstHops(ctx, opts, disjoint, latencyFor)
		} else {
			localFwd, localRev, localErr := r.calculateLocalRoutes(ctx, log, src, dst, opts)
			if localErr == nil && len(localFwd) > 0 && !r.firstHopExcluded(localFwd, opts) {
				opts.note("finder: none of %d disjoint; local-calc path over %s", len(paths[forward]), localFwd[0].TpID.String()[:8])
				log.Debug("diversify: no disjoint first-hop from route finder; using local-calc disjoint path")
				return localFwd, localRev, nil
			}
			// With RequireDisjointFirstHop, report that no disjoint path is left so the caller stops.
			if opts.RequireDisjointFirstHop {
				opts.note("finder: none of %d disjoint and no local-calc path; disjoint required, settling", len(paths[forward]))
				log.Debugf("diversify: no disjoint first hop to %s is free and one was required; the pool has settled", dst)
				return nil, nil, noDisjointFirstHopErr(dst, len(paths[forward]))
			}
			opts.note("finder: none of %d disjoint and no local-calc path; sharing a first hop", len(paths[forward]))
			log.Warnf("diversify: no disjoint first-hop transport to %s is free; extra tunnel shares an existing first hop (aggregation limited)", dst)
		}
	}

	// Keep the reverse off transports the destination already has a leg on. Soft, and the
	// pre-dial gate decides if none is free.
	if len(opts.ExcludeRemoteTransportIDs) > 0 {
		if disjoint := filterDisjointFirstHop(paths[backward], opts.ExcludeRemoteTransportIDs); len(disjoint) > 0 {
			if len(disjoint) != len(paths[backward]) {
				log.Debugf("mux: %d/%d reverse candidate(s) leave the destination over a free transport; preferring those",
					len(disjoint), len(paths[backward]))
			}
			paths[backward] = disjoint
		} else {
			log.Debugf("mux: every reverse candidate leaves %s over a transport its route group already uses; the leg will be skipped before the setup-node dial", dst)
		}
	}

	// A RouteSelectingHook may override the forward pick. Errors fall through to
	// pickDisjointPath.
	if sh, ok := r.conf.DialHook.(RouteSelectingHook); ok && sh != nil && len(paths[forward]) > 0 {
		toHookCandidates := func(hopsList [][]routing.Hop, forward bool) []CandidateInfo {
			out := make([]CandidateInfo, 0, len(hopsList))
			endpoint := src
			if !forward {
				endpoint = dst
			}
			otherEnd := dst
			if !forward {
				otherEnd = src
			}
			for _, hops := range hopsList {
				intermediates := intermediatesOfHops(hops, endpoint, otherEnd)
				hopHex := make([]string, 0, len(intermediates))
				for _, pk := range intermediates {
					hopHex = append(hopHex, pk.Hex())
				}
				latSum := pathLatencyScore(hops, latencyFor, typeFor, throughputFor)
				out = append(out, CandidateInfo{
					Hops:         hopHex,
					EstLatencyMs: int(latSum),
				})
			}
			return out
		}
		fwdHookCandidates := toHookCandidates(paths[forward], true)
		revHookCandidates := toHookCandidates(paths[backward], false)
		info := DialInfo{
			AppName: opts.AppName,
			PeerPK:  dst,
		}
		if sel, herr := sh.SelectRoute(ctx, info, fwdHookCandidates, revHookCandidates); herr != nil {
			log.WithError(herr).Debug("Routing policy SelectRoute errored; falling back to disjoint-path pick.")
		} else if sel.Drop {
			log.WithField("policy_decision", "drop").Info("Routing policy dropped dial at SelectRoute.")
			return nil, nil, ErrDialPolicyDropped
		} else {
			if sel.Distribution.Mode != DistributionUnset {
				opts.Distribution = sel.Distribution
			}
			// Pick each direction separately, since a policy may override only one.
			haveFwd := sel.Chosen >= 0 && sel.Chosen < len(paths[forward])
			haveRev := sel.ReverseChosen >= 0 && sel.ReverseChosen < len(paths[backward])
			if haveFwd || haveRev {
				excludeSet := make(map[cipher.PubKey]struct{}, len(opts.ExcludeIntermediatePKs))
				for _, pk := range opts.ExcludeIntermediatePKs {
					excludeSet[pk] = struct{}{}
				}
				var chosenFwd, chosenRev []routing.Hop
				if haveFwd {
					chosenFwd = paths[forward][sel.Chosen]
				} else if best, ok := pickBestDirection(paths[forward], excludeSet, latencyFor, typeFor, throughputFor); ok {
					chosenFwd = best
				}
				if haveRev {
					chosenRev = paths[backward][sel.ReverseChosen]
				} else if best, ok := pickBestDirection(paths[backward], excludeSet, latencyFor, typeFor, throughputFor); ok {
					chosenRev = best
				}
				if chosenFwd != nil && chosenRev != nil {
					log.
						WithField("policy_chosen", sel.Chosen).
						WithField("policy_reverse_chosen", sel.ReverseChosen).
						Debug("Routing policy selected route(s).")
					return chosenFwd, chosenRev, nil
				}
				log.Debug("Routing policy made a partial pick but no acceptable counterpart; falling back to disjoint pick.")
			}
		}
	}

	fwdPath, revPath, ok := pickDisjointPath(paths[forward], paths[backward], opts.ExcludeIntermediatePKs, latencyFor, typeFor, throughputFor)
	if !ok {
		log.Debugf("No route-finder path avoids the %d excluded intermediates; trying local route calc fallback", len(opts.ExcludeIntermediatePKs))
		localFwd, localRev, localErr := r.calculateLocalRoutes(ctx, log, src, dst, opts)
		if localErr == nil {
			return localFwd, localRev, nil
		}
		return nil, nil, ErrNoRouteFound
	}
	return fwdPath, revPath, nil
}

// pickDisjointPath picks forward and reverse independently, avoiding exclude, by lowest
// latency (nil latencyFor takes the first). ok=false means none fits.
func pickDisjointPath(forward, reverse [][]routing.Hop, exclude []cipher.PubKey, latencyFor func(uuid.UUID) float64, typeFor func(uuid.UUID) string, throughputFor func(uuid.UUID) float64) ([]routing.Hop, []routing.Hop, bool) {
	if len(forward) == 0 || len(reverse) == 0 {
		return nil, nil, false
	}
	if len(exclude) == 0 && latencyFor == nil && typeFor == nil && throughputFor == nil {
		// With no constraint and no ranker, take the first element.
		return forward[0], reverse[0], true
	}
	excludeSet := make(map[cipher.PubKey]struct{}, len(exclude))
	for _, pk := range exclude {
		excludeSet[pk] = struct{}{}
	}
	fwdPath, fwdOK := pickBestDirection(forward, excludeSet, latencyFor, typeFor, throughputFor)
	revPath, revOK := pickBestDirection(reverse, excludeSet, latencyFor, typeFor, throughputFor)
	if !fwdOK || !revOK {
		return nil, nil, false
	}
	return fwdPath, revPath, true
}

// pickBestDirection returns the lowest-latency path avoiding the exclude set, or the first
// acceptable if latencyFor is nil.
func pickBestDirection(paths [][]routing.Hop, excludeSet map[cipher.PubKey]struct{}, latencyFor func(uuid.UUID) float64, typeFor func(uuid.UUID) string, throughputFor func(uuid.UUID) float64) ([]routing.Hop, bool) {
	bestIdx := -1
	bestScore := 0.0
	for i, p := range paths {
		if pathTouchesIntermediate(p, excludeSet) {
			continue
		}
		if latencyFor == nil && typeFor == nil && throughputFor == nil {
			return p, true
		}
		score := pathLatencyScore(p, latencyFor, typeFor, throughputFor)
		if bestIdx < 0 || score < bestScore {
			bestIdx = i
			bestScore = score
		}
	}
	if bestIdx < 0 {
		return nil, false
	}
	return paths[bestIdx], true
}

// firstHopCarrierClass classes a path by its first hop's carrier, the only one this visor
// chooses. Unknown types go with the others.
func firstHopCarrierClass(path []routing.Hop) int {
	if len(path) == 0 {
		return carrierClassOther
	}
	h := path[0]
	switch transport.TypeFromTransportID(h.TpID, h.From, h.To) {
	case tptypes.STCPR, tptypes.QUIC, tptypes.STCP, tptypes.WT, tptypes.WS:
		return carrierClassDirect
	case tptypes.SUDPH:
		return carrierClassHole
	case tptypes.WEBRTC:
		return carrierClassP2P
	default:
		return carrierClassOther
	}
}

// rankByPathLatency orders by prefer list, carrier class, then whole-path latency, with
// unknown hops penalized and unmeasured first hops last. Nothing is dropped.
func rankByPathLatency(cands [][]routing.Hop, latencyFor func(uuid.UUID) float64) [][]routing.Hop {
	if len(cands) < 2 {
		return cands
	}
	type scored struct {
		path    []routing.Hop
		prefer  bool
		class   int
		ms      float64
		unknown bool
	}
	acc := make([]scored, 0, len(cands))
	for _, p := range cands {
		s := scored{path: p, class: firstHopCarrierClass(p), unknown: true, prefer: pathPrefersPK(p)}
		if ms, ok := pathLatencyTotalMs(p, latencyFor); ok {
			s.ms, s.unknown = ms, false
		} else if ms, ok := pathLatencyPartialMs(p, latencyFor); ok {
			s.ms, s.unknown = ms, false
		}
		acc = append(acc, s)
	}
	sort.SliceStable(acc, func(i, j int) bool {
		a, b := acc[i], acc[j]
		// The operator's --dial-prefer-pks list outranks measurement. Empty leaves all equal.
		if a.prefer != b.prefer {
			return a.prefer
		}
		if a.class != b.class {
			return a.class < b.class
		}
		if a.unknown != b.unknown {
			return !a.unknown
		}
		if !a.unknown && a.ms != b.ms {
			return a.ms < b.ms
		}
		return len(a.path) < len(b.path)
	})
	out := make([][]routing.Hop, 0, len(acc))
	for _, s := range acc {
		out = append(out, s.path)
	}
	return out
}

// firstHopLatencyMs returns the first hop's latency in ms from latencyFor then the finder,
// 0 if unmeasured.
func firstHopLatencyMs(path []routing.Hop, latencyFor func(uuid.UUID) float64) float64 {
	if len(path) == 0 {
		return 0
	}
	return hopLatencyMs(path[0], latencyFor)
}

// hopLatencyMs returns one hop's latency in ms from latencyFor then routing.Hop.Latency,
// 0 if unmeasured.
func hopLatencyMs(h routing.Hop, latencyFor func(uuid.UUID) float64) float64 {
	if latencyFor != nil {
		if ms := latencyFor(h.TpID); ms > 0 {
			return ms
		}
	}
	if h.Latency > 0 {
		return h.Latency
	}
	return 0
}

// pathLatencyTotalMs sums every hop's latency. ok is false if the path is empty or any hop
// unmeasured.
func pathLatencyTotalMs(path []routing.Hop, latencyFor func(uuid.UUID) float64) (float64, bool) {
	if len(path) == 0 {
		return 0, false
	}
	var total float64
	for _, h := range path {
		ms := hopLatencyMs(h, latencyFor)
		if ms <= 0 {
			return 0, false
		}
		total += ms
	}
	return total, true
}

// unknownHopPenaltyMs is one unmeasured hop's cost, between a typical and a bad hop. Set live
// via DialUnknownHopPenaltyMs.
const unknownHopPenaltyMs = dialUnknownHopPenaltyDefaultMs

// pathLatencyPartialMs sums known hops plus a penalty per unknown. ok is false if empty or
// the first hop is unmeasured.
func pathLatencyPartialMs(path []routing.Hop, latencyFor func(uuid.UUID) float64) (float64, bool) {
	if firstHopLatencyMs(path, latencyFor) <= 0 {
		return 0, false
	}
	penalty := DialUnknownHopPenaltyMs()
	var total float64
	for _, h := range path {
		if ms := hopLatencyMs(h, latencyFor); ms > 0 {
			total += ms
			continue
		}
		total += penalty
	}
	return total, true
}

// pathLatencyTrail renders candidates' per-hop latencies for `mux info` dial_decision,
// marking probed hops.
func pathLatencyTrail(cands [][]routing.Hop, latencyFor func(uuid.UUID) float64, probed map[uuid.UUID]float64) string {
	out := make([]string, 0, len(cands))
	for _, p := range cands {
		if len(p) == 0 {
			out = append(out, "-")
			continue
		}
		name := p[0].TpID.String()[:8]
		// Name the carrier, since it is the first ranking key.
		if t := transport.TypeFromTransportID(p[0].TpID, p[0].From, p[0].To); t != "" {
			name += "/" + string(t)
		}
		if firstHopLatencyMs(p, latencyFor) <= 0 {
			out = append(out, name+"=unmeasured")
			continue
		}
		parts := make([]string, 0, len(p))
		complete := true
		for _, h := range p {
			ms := hopLatencyMs(h, latencyFor)
			if ms <= 0 {
				parts = append(parts, "unknown")
				complete = false
				continue
			}
			s := fmt.Sprintf("%.0f", ms)
			if _, ok := probed[h.TpID]; ok {
				s += "p"
			}
			parts = append(parts, s)
		}
		if complete {
			// Every hop known: "134+10ms" reads as one end-to-end number.
			out = append(out, name+"="+strings.Join(parts, "+")+"ms")
			continue
		}
		// Spell each known hop's unit so "1ms+unknown" is not read as a total.
		for i, s := range parts {
			if s != "unknown" {
				parts[i] = s + "ms"
			}
		}
		entry := name + "=" + strings.Join(parts, "+")
		if ms, ok := pathLatencyPartialMs(p, latencyFor); ok {
			entry += fmt.Sprintf(" (path latency unknown, ranked by tp latency %.0f ms)", ms)
		}
		out = append(out, entry)
	}
	return strings.Join(out, ", ")
}

// firstHopProbeTimeout bounds the whole concurrent first-hop probe. Unanswered ones sort
// last.
const firstHopProbeTimeout = 2 * time.Second

// latencyProber is one bounded ping, implemented by *transport.ManagedTransport and faked in
// tests.
type latencyProber interface {
	ProbeLatency(ctx context.Context) (float64, error)
}

// probeFirstHopLatencies pings unsampled held first hops in parallel within timeout, since
// idle transports have no sample. Returns what it got.
func probeFirstHopLatencies(
	ctx context.Context,
	cands [][]routing.Hop,
	known func(uuid.UUID) float64,
	probe func(uuid.UUID) latencyProber,
	timeout time.Duration,
) map[uuid.UUID]float64 {
	if len(cands) == 0 || probe == nil {
		return nil
	}
	todo := make(map[uuid.UUID]latencyProber)
	for _, p := range cands {
		if len(p) == 0 {
			continue
		}
		id := p[0].TpID
		if _, seen := todo[id]; seen {
			continue
		}
		if firstHopLatencyMs(p, known) > 0 {
			continue // already measured; no round trip needed
		}
		if pr := probe(id); pr != nil {
			todo[id] = pr
		}
	}
	if len(todo) == 0 {
		return nil
	}

	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var mu sync.Mutex
	out := make(map[uuid.UUID]float64, len(todo))
	var wg sync.WaitGroup
	for id, pr := range todo {
		wg.Add(1)
		go func(id uuid.UUID, pr latencyProber) {
			defer wg.Done()
			ms, err := pr.ProbeLatency(pctx)
			if err != nil || ms <= 0 {
				return // still unmeasured — it will sort last
			}
			mu.Lock()
			out[id] = ms
			mu.Unlock()
		}(id, pr)
	}
	wg.Wait()
	if len(out) == 0 {
		return nil
	}
	return out
}

// rankFreeFirstHops is the one diversify ordering: drop LAN hops, resolve and probe
// latencies, rank by path latency and record it.
func (r *router) rankFreeFirstHops(ctx context.Context, opts *DialOptions, cands [][]routing.Hop, latencyFor func(uuid.UUID) float64) [][]routing.Hop {
	cands, lanDropped := r.filterLANFirstHops(cands)
	if len(lanDropped) > 0 {
		opts.note("excluding %d same-LAN first hop(s) (share our uplink): %s",
			len(lanDropped), firstHopsOf(lanDropped))
	}
	if len(cands) == 0 {
		return cands
	}
	if latencyFor == nil {
		// Build a lookup if none was passed, or second hops are unmeasurable.
		latencyFor, _, _ = r.buildHopLookups(ctx, cands, nil)
	}
	probed := probeFirstHopLatencies(ctx, cands, latencyFor, r.firstHopProber, firstHopProbeTimeout)
	return notePathRanking(opts, cands, mergeProbedLatency(latencyFor, probed), probed)
}

// firstHopProber returns the active prober for a transport this visor holds, or
// nil for one it does not (so a hop deeper in the path is never probed).
func (r *router) firstHopProber(id uuid.UUID) latencyProber {
	if r.tm == nil {
		return nil
	}
	tp := r.tm.Transport(id)
	if tp == nil {
		return nil
	}
	return tp
}

// mergeProbedLatency layers a probe's fresh readings over the dial's existing
// TpID→latency lookup.
func mergeProbedLatency(latencyFor func(uuid.UUID) float64, probed map[uuid.UUID]float64) func(uuid.UUID) float64 {
	if len(probed) == 0 {
		return latencyFor
	}
	return func(id uuid.UUID) float64 {
		if ms, ok := probed[id]; ok && ms > 0 {
			return ms
		}
		if latencyFor == nil {
			return 0
		}
		return latencyFor(id)
	}
}

// notePathRanking ranks cands by path latency and records it on the dial trail. probed marks
// live-measured values.
func notePathRanking(opts *DialOptions, cands [][]routing.Hop, latencyFor func(uuid.UUID) float64, probed map[uuid.UUID]float64) [][]routing.Hop {
	ranked := rankByPathLatency(cands, latencyFor)
	if len(ranked) == 0 {
		return ranked
	}
	opts.note("ranked by carrier class then path latency: %s; chose %s",
		pathLatencyTrail(ranked, latencyFor, probed), firstHopsOf(ranked[:1]))
	return ranked
}

// transportTypeCostMs is a latency-equivalent penalty favoring high-throughput types, since
// webrtc has low RTT but poor throughput. A bias, not a filter.
func transportTypeCostMs(tpType string) float64 {
	switch tptypes.Type(tpType) {
	case tptypes.STCPR, tptypes.QUIC, tptypes.QUICLegacy, tptypes.QUICLegacy2:
		return 0
	case tptypes.SUDPH:
		return 25
	case tptypes.STCP:
		return 50
	case tptypes.WT, tptypes.WTLegacy, tptypes.WS, tptypes.WSLegacy:
		return 150
	case tptypes.WEBRTC:
		return 300
	case tptypes.DMSG:
		return 400
	default:
		return 100 // unknown type — mild penalty, below webrtc
	}
}

// transportCostMs penalizes by measured throughput (bytes/s), else the type prior. Scaled
// by live knobs (settings_dial.go).
func transportCostMs(tpType string, throughputBps float64) float64 {
	if throughputBps <= 0 {
		return transportTypeCostMs(tpType) * DialTypePriorScale() // no measurement yet — type prior
	}
	var band float64
	switch {
	case throughputBps >= 5_000_000:
		band = 0
	case throughputBps >= 1_250_000:
		band = 25
	case throughputBps >= 250_000:
		band = 100
	case throughputBps >= 50_000:
		band = 250
	default:
		band = 400 // measured slow — worse than the webrtc prior
	}
	return band * DialThroughputPriorScale()
}

// pathLatencyScore sums hop latency, with unknown at unknownLatencyCostMs (1000ms), plus
// type cost if typeFor is set.
func pathLatencyScore(path []routing.Hop, latencyFor func(uuid.UUID) float64, typeFor func(uuid.UUID) string, throughputFor func(uuid.UUID) float64) float64 {
	unknownLatencyCostMs := DialUnknownLatencyCostMs()
	var total float64
	for _, h := range path {
		var ms float64
		if latencyFor != nil {
			ms = latencyFor(h.TpID)
		}
		if ms <= 0 {
			total += unknownLatencyCostMs
		} else {
			total += ms
		}
		// Penalize by measured capacity, else type prior. A nil typeFor scores RTT only.
		if typeFor != nil {
			var tp float64
			if throughputFor != nil {
				tp = throughputFor(h.TpID)
			}
			total += transportCostMs(typeFor(h.TpID), tp)
		}
	}
	return total
}

// findRouteNum returns routes to request per edge: 0 for mux off (finder default), else
// mux+headroom, floored at the old default.
func findRouteNum(mux int) uint16 {
	if mux <= 0 {
		return 0
	}
	n := mux + DialMuxRouteHeadroom()
	if floor := DialRouteCandidates(); n < floor {
		n = floor
	}
	if n > math.MaxUint16 {
		n = math.MaxUint16
	}
	return uint16(n) //nolint:gosec // clamped to MaxUint16 above
}

// findRouteNumFor gives diversify dials a window (dial.diversify_candidates), since
// asking for 3 returns the same taken routes every time.
func findRouteNumFor(mux int, opts *DialOptions) uint16 {
	n := findRouteNum(mux)
	if opts == nil || !opts.DiversifyTransports || !opts.RequireDisjointFirstHop {
		return n
	}
	want := min(DialDiversifyCandidates(), math.MaxUint16)
	if uint16(want) > n { //nolint:gosec // clamped to MaxUint16 above
		return uint16(want) //nolint:gosec // clamped to MaxUint16 above
	}
	return n
}
