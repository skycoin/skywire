// Package router pkg/router/parallel_route_setup.go c2-net-routing
//
// Races candidate routes. All share one descriptor, so reservations run concurrently but
// handshakes run one at a time, and the first to complete wins.
package router

import (
	"context"
	"maps"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/routing"
)

// suspectHopPenaltyMs is the soft score penalty per suspect intermediate, so clean paths
// rank first without excluding any.
const suspectHopPenaltyMs = 2000.0

// suspectCount returns how many INTERMEDIATE hops of a forward path are
// currently suspect. Endpoints (src/dst) are never counted.
func (c *suspectHopCache) suspectCount(path []routing.Hop, src, dst cipher.PubKey, now time.Time) int {
	if c == nil || len(path) == 0 {
		return 0
	}
	n := 0
	for _, pk := range intermediatePKsOfPath(path, src, dst) {
		if c.isSuspect(pk, now) {
			n++
		}
	}
	return n
}

// effectiveParallelK is the candidate count from opts or config, clamped to
// [1, maxParallelRouteSetup].
func (r *router) effectiveParallelK(opts *DialOptions) int {
	k := 0
	if opts != nil && opts.ParallelRouteSetup > 0 {
		k = opts.ParallelRouteSetup
	} else if r.conf != nil {
		k = r.conf.ParallelRouteSetup
	}
	if k <= 0 {
		k = 1
	}
	if k > maxParallelRouteSetup {
		k = maxParallelRouteSetup
	}
	return k
}

// hasRouteSelectingHook reports a RouteSelectingHook. The race is then skipped, so the
// policy's choice holds.
func (r *router) hasRouteSelectingHook() bool {
	if r.conf == nil || r.conf.DialHook == nil {
		return false
	}
	_, ok := r.conf.DialHook.(RouteSelectingHook)
	return ok
}

// candidateOutcome is one candidate's phase-1 (dial/reserve) result.
type candidateOutcome struct {
	idx   int
	rules routing.EdgeRules
	node  cipher.PubKey // connected setup node (for ReorderSetupNodes); may be null
	err   error
}

// dialFn reserves route IDs across one candidate's hops (phase 1, concurrent).
type dialFn func(ctx context.Context, cand routing.BidirectionalRoute) (routing.EdgeRules, cipher.PubKey, error)

// handshakeFn installs rules and completes the handshake for one candidate. On failure it
// must leave no local state.
type handshakeFn func(ctx context.Context, cand routing.BidirectionalRoute, rules routing.EdgeRules) (*NoiseRouteGroup, error)

// raceCandidateSetup returns the first candidate to handshake and cancels the rest. onLoser
// runs for each failure. Losers leave no local rules.
func (r *router) raceCandidateSetup(
	ctx context.Context,
	log *logging.Logger,
	candidates []routing.BidirectionalRoute,
	dial dialFn,
	handshake handshakeFn,
	onLoser func(cand routing.BidirectionalRoute),
) (*NoiseRouteGroup, routing.EdgeRules, int, error) {
	if log == nil {
		log = r.logger
	}
	if len(candidates) == 0 {
		return nil, routing.EdgeRules{}, -1, ErrNoRouteFound
	}

	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan candidateOutcome, len(candidates))
	for i, c := range candidates {
		go func(i int, c routing.BidirectionalRoute) {
			rules, node, err := dial(raceCtx, c)
			ch <- candidateOutcome{idx: i, rules: rules, node: node, err: err}
		}(i, c)
	}

	pending := len(candidates)
	var lastErr error
	for pending > 0 {
		select {
		case <-ctx.Done():
			return nil, routing.EdgeRules{}, -1, ctx.Err()
		case out := <-ch:
			pending--
			if out.err != nil {
				lastErr = out.err
				// Penalize a failed reservation's intermediates.
				if onLoser != nil {
					onLoser(candidates[out.idx])
				}
				continue
			}
			// Reservation succeeded. Prioritize the setup node that worked for
			// the next dial (same as the sequential path).
			if !out.node.Null() {
				r.setupNodePromote(out.node)
			}
			// Serial handshake stage (shared descriptor forbids concurrency).
			nrg, herr := handshake(ctx, candidates[out.idx], out.rules)
			if herr != nil {
				lastErr = herr
				if onLoser != nil {
					onLoser(candidates[out.idx])
				}
				// If the parent dial ctx died, stop — the whole dial is done.
				if ctx.Err() != nil {
					return nil, routing.EdgeRules{}, -1, ctx.Err()
				}
				log.WithError(herr).Debugf("raced candidate %d failed handshake; trying next reserved candidate", out.idx)
				continue
			}
			// WINNER. Cancel remaining in-flight reservations and return the
			// working route immediately.
			cancel()
			log.Debugf("raced candidate %d won route setup (of %d)", out.idx, len(candidates))
			return nrg, out.rules, out.idx, nil
		}
	}
	if lastErr == nil {
		lastErr = ErrNoRouteFound
	}
	return nil, routing.EdgeRules{}, -1, lastErr
}

// fetchCandidateRoutes queries the finder once for up to k candidates, best effort. With
// fewer than 2 the caller falls back to fetchBestRoutes.
func (r *router) fetchCandidateRoutes(
	ctx context.Context,
	log *logging.Logger,
	src, dst cipher.PubKey,
	opts *DialOptions,
	baseMinHops uint16,
	keepAlive time.Duration,
	desc routing.RouteDescriptor,
	k int,
) ([]routing.BidirectionalRoute, error) {
	if log == nil {
		log = r.logger
	}
	if opts == nil {
		opts = DefaultDialOptions() // nolint
	}
	if k < 1 {
		k = 1
	}

	forward := [2]cipher.PubKey{src, dst}
	backward := [2]cipher.PubKey{dst, src}

	fwdEff := opts.EffectiveMinHops(true)
	revEff := opts.EffectiveMinHops(false)
	fwdMinHops := baseMinHops
	revMinHops := baseMinHops
	if fwdEff > 0 {
		fwdMinHops = uint16(fwdEff) //nolint:gosec // CLI-bounded small values
	}
	if revEff > 0 {
		revMinHops = uint16(revEff) //nolint:gosec // CLI-bounded small values
	}

	// Request enough candidates to actually have K to race — the mux degree
	// OR k + headroom, whichever is larger.
	num := findRouteNumFor(opts.EffectiveMuxRoutes(true), opts)
	if rn := findRouteNumFor(opts.EffectiveMuxRoutes(false), opts); rn > num {
		num = rn
	}
	wantK := uint16(k + muxRouteHeadroom) //nolint:gosec // k is clamped small
	if wantK > num {
		num = wantK
	}
	if num < baseRouteCandidates {
		num = baseRouteCandidates
	}

	var paths map[routing.PathEdges][][]routing.Hop
	var err error
	if fwdMinHops == revMinHops {
		paths, err = r.conf.RouteFinder.FindRoutes(ctx, []routing.PathEdges{forward, backward},
			&rfclient.RouteOptions{MinHops: fwdMinHops, MaxHops: r.conf.MaxHops, NumRoutes: num})
	} else {
		var fwdPaths, revPaths map[routing.PathEdges][][]routing.Hop
		fwdPaths, err = r.conf.RouteFinder.FindRoutes(ctx, []routing.PathEdges{forward},
			&rfclient.RouteOptions{MinHops: fwdMinHops, MaxHops: r.conf.MaxHops, NumRoutes: num})
		if err == nil {
			revPaths, err = r.conf.RouteFinder.FindRoutes(ctx, []routing.PathEdges{backward},
				&rfclient.RouteOptions{MinHops: revMinHops, MaxHops: r.conf.MaxHops, NumRoutes: num})
		}
		if err == nil {
			paths = make(map[routing.PathEdges][][]routing.Hop, 2)
			maps.Copy(paths, fwdPaths)
			maps.Copy(paths, revPaths)
		}
	}
	if err != nil {
		return nil, err
	}

	latencyFor, typeFor, throughputFor := r.buildHopLookups(ctx, paths[forward], paths[backward])
	fwdCands := rejectDMSGMultihop(paths[forward], typeFor)
	revCands := rejectDMSGMultihop(paths[backward], typeFor)

	// Apply ExcludeTransportTypes as fetchBestRoutes does, or a flaky type leaks into the pool.
	if len(r.conf.ExcludeTransportTypes) > 0 {
		if filtered := rejectExcludedTypes(fwdCands, typeFor, r.conf.ExcludeTransportTypes); len(filtered) != len(fwdCands) {
			log.Debugf("excluded %d forward candidate(s) by transport type %v", len(fwdCands)-len(filtered), r.conf.ExcludeTransportTypes)
			fwdCands = filtered
		}
		if filtered := rejectExcludedTypes(revCands, typeFor, r.conf.ExcludeTransportTypes); len(filtered) != len(revCands) {
			log.Debugf("excluded %d reverse candidate(s) by transport type %v", len(revCands)-len(filtered), r.conf.ExcludeTransportTypes)
			revCands = filtered
		}
	}

	// With DiversifyTransports keep off siblings' first hops. If none remain, return no route so
	// the sequential disjoint fallback runs.
	if opts.DiversifyTransports && len(opts.ExcludeTransportIDs) > 0 {
		disjoint := r.freeFirstHops(fwdCands, opts)
		if len(disjoint) == 0 {
			log.Debugf("diversify: none of %d candidate(s) leave over a free first-hop transport; deferring to the sequential dial", len(fwdCands))
			opts.note("K-race: none of %d candidate(s) disjoint; sequential dial", len(fwdCands))
			return nil, ErrNoRouteFound
		}
		if len(disjoint) != len(fwdCands) {
			log.Debugf("diversify: %d/%d candidate(s) leave over a disjoint first-hop transport; racing those", len(disjoint), len(fwdCands))
		}
		opts.note("K-race: %d/%d candidate(s) disjoint", len(disjoint), len(fwdCands))
		// Rank free first hops by latency, or the finder's arbitrary order picks one.
		fwdCands = r.rankFreeFirstHops(ctx, opts, disjoint, latencyFor)
	}

	fwdRanked := r.rankCandidatePaths(fwdCands, src, dst, opts.ExcludeIntermediatePKs, latencyFor, typeFor, throughputFor, k)
	revRanked := r.rankCandidatePaths(revCands, dst, src, opts.ExcludeIntermediatePKs, latencyFor, typeFor, throughputFor, k)
	if len(fwdRanked) == 0 || len(revRanked) == 0 {
		return nil, ErrNoRouteFound
	}

	// Zip forward and reverse, reusing the best reverse when there are fewer.
	n := len(fwdRanked)
	out := make([]routing.BidirectionalRoute, 0, n)
	for i := range n {
		rev := revRanked[i%len(revRanked)]
		out = append(out, routing.BidirectionalRoute{
			Desc:      desc,
			KeepAlive: keepAlive,
			Forward:   fwdRanked[i],
			Reverse:   rev,
		})
	}
	log.Debugf("assembled %d race candidate(s) to %s (requested k=%d)", len(out), dst, k)
	return out, nil
}

// rankCandidatePaths returns up to k paths from one direction, scored by latency plus
// suspect penalty, preferring disjoint intermediates.
func (r *router) rankCandidatePaths(
	paths [][]routing.Hop,
	from, to cipher.PubKey,
	hardExclude []cipher.PubKey,
	latencyFor func(uuid.UUID) float64,
	typeFor func(uuid.UUID) string,
	throughputFor func(uuid.UUID) float64,
	k int,
) [][]routing.Hop {
	if len(paths) == 0 || k < 1 {
		return nil
	}
	excludeSet := make(map[cipher.PubKey]struct{}, len(hardExclude))
	for _, pk := range hardExclude {
		excludeSet[pk] = struct{}{}
	}
	now := time.Now()

	type scored struct {
		path  []routing.Hop
		score float64
	}
	acc := make([]scored, 0, len(paths))
	for _, p := range paths {
		if pathTouchesIntermediate(p, excludeSet) {
			continue
		}
		s := pathLatencyScore(p, latencyFor, typeFor, throughputFor)
		s += float64(r.suspects.suspectCount(p, from, to, now)) * suspectHopPenaltyMs
		acc = append(acc, scored{path: p, score: s})
	}
	if len(acc) == 0 {
		return nil
	}
	// Stable sort by ascending score.
	for i := 1; i < len(acc); i++ {
		for j := i; j > 0 && acc[j].score < acc[j-1].score; j-- {
			acc[j], acc[j-1] = acc[j-1], acc[j]
		}
	}

	out := make([][]routing.Hop, 0, k)
	used := make(map[cipher.PubKey]struct{})
	taken := make([]bool, len(acc))
	// Pass 1: greedily take disjoint candidates.
	for i := range acc {
		if len(out) >= k {
			break
		}
		inter := intermediatePKsOfPath(acc[i].path, from, to)
		overlap := false
		for _, pk := range inter {
			if _, hit := used[pk]; hit {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		out = append(out, acc[i].path)
		taken[i] = true
		for _, pk := range inter {
			used[pk] = struct{}{}
		}
	}
	// Pass 2: fill remaining slots with the next-best untaken candidates.
	for i := range acc {
		if len(out) >= k {
			break
		}
		if taken[i] {
			continue
		}
		out = append(out, acc[i].path)
	}
	return out
}
