// Package router pkg/router/router_dial_local.go c2-net-routing
package router

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// buildHopLookups returns latency (ms) and type lookups from local transports, described
// hops, then a TPD snapshot. typeFor returns "" for unknown IDs.
func (r *router) buildHopLookups(ctx context.Context, fwd, rev [][]routing.Hop) (latencyFor func(uuid.UUID) float64, typeFor func(uuid.UUID) string, throughputFor func(uuid.UUID) float64) {
	unique := make(map[uuid.UUID]struct{})
	// Hops described by the finder (Type set) need no snapshot, which would pin TPD's whole
	// graph feed.
	described := make(map[uuid.UUID]routing.Hop)
	for _, paths := range [][][]routing.Hop{fwd, rev} {
		for _, p := range paths {
			for _, h := range p {
				unique[h.TpID] = struct{}{}
				if h.Type != "" {
					described[h.TpID] = h
				}
			}
		}
	}
	latencyCache := make(map[uuid.UUID]float64, len(unique))
	typeCache := make(map[uuid.UUID]string, len(unique))
	throughputCache := make(map[uuid.UUID]float64, len(unique))

	var misses []uuid.UUID
	for id := range unique {
		// Local transport first — constant-time map read, with the
		// freshest latency stats this visor holds.
		if r.tm != nil {
			if tp := r.tm.Transport(id); tp != nil {
				if stats := tp.GetLatencyStats(); stats.Avg > 0 {
					latencyCache[id] = stats.Avg
				}
				typeCache[id] = string(tp.Entry.Type)
				if bps := tp.GetThroughputBps(); bps > 0 {
					throughputCache[id] = bps
				}
				// A local transport with no sample yet (Avg 0) falls through to the snapshot, or first-hop
				// ranking loses its signal.
				if _, known := latencyCache[id]; known {
					continue
				}
			}
		}
		if h, ok := described[id]; ok {
			// Fill only what the local pass could not.
			if _, known := latencyCache[id]; !known && h.Latency > 0 {
				latencyCache[id] = h.Latency
			}
			if typeCache[id] == "" {
				typeCache[id] = h.Type
			}
			if _, known := throughputCache[id]; !known && h.ThroughputBps > 0 {
				throughputCache[id] = h.ThroughputBps
			}
			continue
		}
		misses = append(misses, id)
	}

	// Use one cached GetAllTransports snapshot, since per-ID fetches exceed TPD's 30 req/min
	// limit and the group never assembles.
	if len(misses) > 0 && r.tm != nil && r.tm.Conf != nil && r.tm.Conf.DiscoveryClient != nil && r.tpdCache != nil &&
		routersettings.DialLocalGraph.Bool() {
		snap, err := r.tpdCache.snapshot(ctx, r.tm.Conf.DiscoveryClient.GetAllTransports, versionProbe(r.tm.Conf.DiscoveryClient))
		if err != nil {
			// snap is nil only on a cold-cache failure. Unknown hops degrade gracefully.
			r.logger.WithError(err).Debug("buildHopLookups: transport snapshot refresh failed; using local + any stale data")
		}
		if snap != nil {
			for _, id := range misses {
				entry := snap.byID[id]
				if entry == nil {
					continue
				}
				// Fill only gaps, since a local transport's own readings are fresher than TPD's.
				if _, known := latencyCache[id]; !known && entry.Latency > 0 {
					latencyCache[id] = entry.Latency
				}
				if typeCache[id] == "" {
					typeCache[id] = string(entry.Type)
				}
				if _, known := throughputCache[id]; !known && entry.ThroughputBps > 0 {
					throughputCache[id] = entry.ThroughputBps
				}
			}
		}
	}

	return func(id uuid.UUID) float64 { return latencyCache[id] },
		func(id uuid.UUID) string { return typeCache[id] },
		func(id uuid.UUID) float64 { return throughputCache[id] }
}

// errLocalGraphOff is calculateLocalRoutes' answer for a multi-hop route on a
// visor that does not hold the transport graph (dial.local_graph off).
var errLocalGraphOff = errors.New("local route calculation is off on this visor (dial.local_graph): no direct transport to the destination")

// localTransportGraph returns the graph for local calculation. gen is the snapshot
// generation for the memo, 0 without a cache.
func (r *router) localTransportGraph(ctx context.Context, dc transport.DiscoveryClient) (g localBFSGraph, all []*transport.Entry, gen uint64, err error) {
	if !routersettings.DialLocalGraph.Bool() {
		return g, nil, 0, errLocalGraphOff
	}
	if r.tpdCache != nil {
		snap, serr := r.tpdCache.snapshot(ctx, dc.GetAllTransports, versionProbe(dc))
		if snap == nil {
			// Cold-cache failure only: a stale snapshot is returned non-nil.
			return g, nil, 0, fmt.Errorf("failed to fetch transport discovery data: %w", serr)
		}
		g = localBFSGraph{byEdge: snap.byEdge, latencyByID: snap.latencyByID, typeByID: snap.typeByID, throughputByID: snap.throughputByID}
		return g, snap.entries, snap.gen, nil
	}
	all, err = dc.GetAllTransports(ctx)
	if err != nil {
		return g, nil, 0, fmt.Errorf("failed to fetch transport discovery data: %w", err)
	}
	g.byEdge, g.latencyByID, g.typeByID, g.throughputByID = deriveTransportLookups(all)
	return g, all, 0, nil
}

// directRoute returns the best-type 1-hop route over an open local transport without the TPD
// bulk fetch, or ok=false.
func (r *router) directRoute(src, dst cipher.PubKey) (fwd, rev []routing.Hop, ok bool) {
	if r.tm == nil {
		return nil, nil, false
	}
	type cand struct {
		id     uuid.UUID
		tpType string
	}
	var cands []cand
	r.tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		// Mirror calculateLocalRoutes' direct probe: skip closed / pong-dead legs
		// and setup-labeled (RSN control-plane) transports, and match dst.
		if tp == nil || tp.Closed() || tp.Entry.Label == transport.LabelSetup {
			return true
		}
		if tp.Entry.RemoteEdge(src) == dst {
			cands = append(cands, cand{id: tp.Entry.ID, tpType: string(tp.Entry.Type)})
		}
		return true
	})
	if len(cands) == 0 {
		return nil, nil, false
	}
	slices.SortStableFunc(cands, func(a, b cand) int {
		return cmp.Compare(tptypes.TypePreference(tptypes.Type(a.tpType)), tptypes.TypePreference(tptypes.Type(b.tpType)))
	})
	id := cands[0].id
	return []routing.Hop{{TpID: id, From: src, To: dst}}, []routing.Hop{{TpID: id, From: dst, To: src}}, true
}

// directRoutes returns every live direct route, lowest measured latency first and type
// preference as tiebreak.
func (r *router) directRoutes(src, dst cipher.PubKey) [][]routing.Hop {
	if r.tm == nil {
		return nil
	}
	type cand struct {
		id        uuid.UUID
		tpType    string
		latencyMs float64
	}
	var cands []cand
	r.tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp == nil || tp.Closed() || tp.Entry.Label == transport.LabelSetup {
			return true
		}
		if tp.Entry.RemoteEdge(src) == dst {
			cands = append(cands, cand{id: tp.Entry.ID, tpType: string(tp.Entry.Type), latencyMs: tp.GetLatency()})
		}
		return true
	})
	if len(cands) == 0 {
		return nil
	}
	slices.SortStableFunc(cands, func(a, b cand) int {
		return cmp.Compare(tptypes.TypePreference(tptypes.Type(a.tpType)), tptypes.TypePreference(tptypes.Type(b.tpType)))
	})
	out := make([][]routing.Hop, 0, len(cands))
	for _, c := range cands {
		out = append(out, []routing.Hop{{TpID: c.id, From: src, To: dst, Latency: c.latencyMs}})
	}
	return rankByPathLatency(out, nil)
}

// calculateLocalRoutes finds direct, self-ping and BFS routes over the local graph up to
// Config.MaxHops, honoring DialOptions. Deterministic.
func (r *router) calculateLocalRoutes(ctx context.Context, log *logging.Logger, src, dst cipher.PubKey, opts *DialOptions) (fwd, rev []routing.Hop, err error) {
	if log == nil {
		log = r.logger
	}
	dialOpts := opts
	if r.tm == nil {
		return nil, nil, errors.New("transport manager not available")
	}

	dc := r.tm.Conf.DiscoveryClient
	if dc == nil {
		return nil, nil, errors.New("discovery client not available")
	}

	selfPing := src == dst
	log.Debugf("Calculating route locally from %s to %s (self-ping=%v)", src, dst, selfPing)

	// Collect local transports
	var localTps []localTpRef

	r.tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp == nil {
			return true
		}
		// Skip closed transports, including those pruned by pong-liveness.
		if tp.Closed() {
			return true
		}
		// Exclude "setup" labeled transports — those are for RSN control-plane
		// traffic only and must not be used as hops in data routes.
		if tp.Entry.Label == transport.LabelSetup {
			return true
		}
		localTps = append(localTps, localTpRef{
			id:       tp.Entry.ID,
			remotePK: tp.Entry.RemoteEdge(src),
			tpType:   string(tp.Entry.Type),
		})
		return true
	})

	if len(localTps) == 0 {
		return nil, nil, errors.New("no local transports available")
	}

	// Sort local transports by type preference so direct types (STCPR > SUDPH > STCP)
	// are tried before DMSG. WalkTransports iteration order is undefined.
	sort.Stable(localTpsByTypePref(localTps))

	log.Debugf("Found %d local transports", len(localTps))

	// Apply first-hop exclusions (transport, peer, IP) here, or the caller rejects the same path
	// on every pool dial and it stops finding new ones.
	var (
		exclTpID  map[uuid.UUID]struct{}
		exclPeer  map[cipher.PubKey]struct{}
		exclHopIP map[string]struct{}
	)
	if dialOpts != nil {
		if len(dialOpts.ExcludeTransportIDs) > 0 {
			exclTpID = make(map[uuid.UUID]struct{}, len(dialOpts.ExcludeTransportIDs))
			for _, id := range dialOpts.ExcludeTransportIDs {
				exclTpID[id] = struct{}{}
			}
		}
		if len(dialOpts.ExcludeFirstHopPeers) > 0 {
			exclPeer = make(map[cipher.PubKey]struct{}, len(dialOpts.ExcludeFirstHopPeers))
			for _, pk := range dialOpts.ExcludeFirstHopPeers {
				exclPeer[pk] = struct{}{}
			}
		}
		if len(dialOpts.ExcludeFirstHopIPs) > 0 {
			exclHopIP = make(map[string]struct{}, len(dialOpts.ExcludeFirstHopIPs))
			for _, ip := range dialOpts.ExcludeFirstHopIPs {
				exclHopIP[ip] = struct{}{}
			}
		}
	}
	excludeFirstHop := len(exclTpID) > 0 || len(exclPeer) > 0 || len(exclHopIP) > 0
	// localFirstHopHeld reports whether a sibling tunnel already leaves over
	// this local transport — by ID, by peer, or by the peer's IP.
	localFirstHopHeld := func(tp localTpRef) bool {
		if _, bad := exclTpID[tp.id]; bad {
			return true
		}
		if _, bad := exclPeer[tp.remotePK]; bad {
			return true
		}
		if len(exclHopIP) > 0 && r.tm != nil {
			if mt := r.tm.Transport(tp.id); mt != nil {
				if ip := mt.RemoteIP(); ip != "" {
					if _, bad := exclHopIP[ip]; bad {
						return true
					}
				}
			}
		}
		return false
	}

	// Skip the direct probe if min-hops is 2+. Use the max of both directions and the global
	// setting, or a min_hops=3 dial goes direct.
	bfsMinHops := int(r.EffectiveMinHops(dialOpts))
	allowDirect := bfsMinHops <= 1

	// Check for direct (1-hop) route first
	for _, tp := range localTps {
		if !allowDirect {
			break
		}
		if tp.remotePK == dst {
			// Skip DMSG transports for mux (DMSG is a relay, not suitable for multiplexing)
			if dialOpts != nil && dialOpts.ExcludeDMSG && tp.tpType == "dmsg" {
				log.Debugf("Skipping DMSG transport %s (excluded for mux)", tp.id)
				continue
			}
			// Skip a first hop a sibling holds, or the pool clones the direct tunnel.
			if localFirstHopHeld(tp) {
				log.Debugf("Skipping excluded transport %s to destination", tp.id)
				dialOpts.note("local: skipped excluded direct tp %s", tp.id.String()[:8])
				continue
			}
			log.Debugf("Found direct transport to destination: %s (type=%s)", tp.id, tp.tpType)
			dialOpts.note("local: direct tp %s (%s)", tp.id.String()[:8], tp.tpType)
			fwdHop := routing.Hop{TpID: tp.id, From: src, To: dst}
			revHop := routing.Hop{TpID: tp.id, From: dst, To: src}
			return []routing.Hop{fwdHop}, []routing.Hop{revHop}, nil
		}
	}

	// Past the direct check we need the whole graph. It comes from the tpdCache snapshot with
	// lookups derived once, to avoid GC churn on wasm.
	g, allEntries, snapGen, err := r.localTransportGraph(ctx, dc)
	if err != nil {
		if !errors.Is(err, errLocalGraphOff) {
			log.WithError(err).Warn("Failed to fetch all transports for route calculation")
		}
		return nil, nil, err
	}
	transportsByEdge, tpLatencyMs, tpTypeOf, tpThroughput := g.byEdge, g.latencyByID, g.typeByID, g.throughputByID
	log.Debugf("Built transport cache with %d entries covering %d visors", len(allEntries), len(transportsByEdge))

	// For self-ping, try 2-hop route through any available transport partner
	// This allows testing the full route setup even without a direct self-transport
	if selfPing {
		log.Debug("Self-ping: looking for 2-hop loopback route through transport partner")
		for _, tp := range localTps {
			intermediatePK := tp.remotePK
			if intermediatePK == src {
				// Skip actual self-transports (already checked above)
				continue
			}

			// For self-ping via 2-hop: src -> intermediate -> src
			// We need the intermediate to have a transport back to us
			intermediateEntries := transportsByEdge[intermediatePK]
			if len(intermediateEntries) == 0 {
				continue
			}

			for _, entry := range intermediateEntries {
				if entry == nil {
					continue
				}
				remotePK := entry.RemoteEdge(intermediatePK)
				if remotePK == src {
					log.Debugf("Found 2-hop self-ping route via %s (tp1=%s, tp2=%s)", intermediatePK, tp.id, entry.ID)
					// Build loopback route: src -> intermediate -> src
					fwdHop1 := routing.Hop{TpID: tp.id, From: src, To: intermediatePK}
					fwdHop2 := routing.Hop{TpID: entry.ID, From: intermediatePK, To: src}

					// Reverse is the same for self-ping
					revHop1 := routing.Hop{TpID: entry.ID, From: src, To: intermediatePK}
					revHop2 := routing.Hop{TpID: tp.id, From: intermediatePK, To: src}

					return []routing.Hop{fwdHop1, fwdHop2}, []routing.Hop{revHop1, revHop2}, nil
				}
			}
		}
		return nil, nil, errors.New("self-ping: no 2-hop loopback route found through transport partners")
	}

	// Build the intermediate exclude set once, outside the hot loop.
	var excludeIntermediates map[cipher.PubKey]struct{}
	if dialOpts != nil && len(dialOpts.ExcludeIntermediatePKs) > 0 {
		excludeIntermediates = make(map[cipher.PubKey]struct{}, len(dialOpts.ExcludeIntermediatePKs))
		for _, pk := range dialOpts.ExcludeIntermediatePKs {
			excludeIntermediates[pk] = struct{}{}
		}
	}

	// BFS returns the shortest path with at least minHops, children sorted by PK so results are
	// deterministic.
	minHops := 2
	if bfsMinHops > 0 {
		minHops = bfsMinHops
	}
	// MaxHops comes from config, default 7, to bound the BFS.
	maxHops := int(r.conf.MaxHops)
	if maxHops == 0 {
		maxHops = 7
	}

	// Memoize the BFS except with exclusions, since rerunning it pegs the wasm thread. The
	// generation is snapGen, as the CXO sync time is often zero.
	var (
		memoKey localRouteKey
		// Transport-ID exclusions shape the answer too (a diversify dial's first-hop
		// exclusions), so a dial carrying them must not be served another dial's path.
		memoEnabled = len(excludeIntermediates) == 0 && !excludeFirstHop && r.localRoutes != nil && snapGen != 0
		localSig    uint64
	)
	if memoEnabled {
		localSig = localTpSignature(localTps)
		memoKey = localRouteKey{src: src, dst: dst, min: minHops, max: maxHops}
		if fwd, rev, found, ok := r.localRoutes.get(snapGen, localSig, memoKey); ok {
			if !found {
				log.Debugf("Local-route memo hit (no path) %s→%s (min=%d max=%d)", src, dst, minHops, maxHops)
				return nil, nil, fmt.Errorf("local BFS found no path to %s with min_hops=%d max_hops=%d", dst, minHops, maxHops)
			}
			log.Debugf("Local-route memo hit %s→%s (min=%d max=%d)", src, dst, minHops, maxHops)
			dialOpts.note("local: memo hit, first hops [%s]", firstHopsOf([][]routing.Hop{fwd}))
			return fwd, rev, nil
		}
	}

	// Start from unheld first hops. If all are held, use them all and let the caller decide.
	bfsTps := localTps
	if excludeFirstHop {
		keep := make([]localTpRef, 0, len(localTps))
		for _, tp := range localTps {
			if !localFirstHopHeld(tp) {
				keep = append(keep, tp)
			}
		}
		if len(keep) > 0 {
			bfsTps = keep
			dialOpts.note("local: %d of %d first hops free after exclusions", len(keep), len(localTps))
		} else {
			dialOpts.note("local: all %d first hops held; searching them anyway", len(localTps))
		}
	}

	best, level, found := localRouteBFS(src, dst, bfsTps, localBFSGraph{
		byEdge:         transportsByEdge,
		latencyByID:    tpLatencyMs,
		typeByID:       tpTypeOf,
		throughputByID: tpThroughput,
	}, excludeIntermediates, minHops, maxHops)
	if !found {
		// Cache misses too, since they exhaust the graph and are retried.
		if memoEnabled {
			r.localRoutes.putMiss(snapGen, localSig, memoKey)
		}
		return nil, nil, fmt.Errorf("local BFS found no path to %s with min_hops=%d max_hops=%d", dst, minHops, maxHops)
	}
	log.Debugf("Local BFS found %d-hop route via %v", level, hopPath(best))
	dialOpts.note("local: %d-hop BFS path, first hops [%s]", level, firstHopsOf([][]routing.Hop{best}))
	revPath := reverseHops(best)
	if memoEnabled {
		r.localRoutes.put(snapGen, localSig, memoKey, best, revPath)
	}
	return best, revPath, nil
}

// localRouteMemo caches the BFS result, or wasm GC starves the handshake. It resets when the
// snapshot or local transports change. No mux exclusions.
type localRouteMemo struct {
	mu       sync.Mutex
	gen      uint64
	localSig uint64
	m        map[localRouteKey]localRoutePair
}

type localRouteKey struct {
	src, dst cipher.PubKey
	min, max int
}

// localRoutePair is one memoized answer. found=false caches "no path", which is the costly
// case.
type localRoutePair struct {
	fwd, rev []routing.Hop
	found    bool
}

func newLocalRouteMemo() *localRouteMemo { return &localRouteMemo{} }

// get returns the cached answer for the current generation and signature. ok=false means
// recompute, and found=false means no path.
func (c *localRouteMemo) get(gen, sig uint64, k localRouteKey) (fwd, rev []routing.Hop, found, ok bool) {
	if c == nil {
		return nil, nil, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || c.gen != gen || c.localSig != sig {
		return nil, nil, false, false
	}
	p, hit := c.m[k]
	if !hit {
		return nil, nil, false, false
	}
	if !p.found {
		return nil, nil, false, true
	}
	return append([]routing.Hop(nil), p.fwd...), append([]routing.Hop(nil), p.rev...), true, true
}

// put stores (fwd, rev) copies for k, resetting the whole generation first when the
// snapshot generation or local signature moved (keeps the map fresh and bounded).
func (c *localRouteMemo) put(gen, sig uint64, k localRouteKey, fwd, rev []routing.Hop) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reseatLocked(gen, sig)
	c.m[k] = localRoutePair{
		fwd:   append([]routing.Hop(nil), fwd...),
		rev:   append([]routing.Hop(nil), rev...),
		found: true,
	}
}

// putMiss records that k has no acceptable path in this generation.
func (c *localRouteMemo) putMiss(gen, sig uint64, k localRouteKey) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reseatLocked(gen, sig)
	c.m[k] = localRoutePair{}
}

// reseatLocked drops the whole map when the generation moved, so a stale route
// is never served and the map stays bounded to one graph's worth of entries.
func (c *localRouteMemo) reseatLocked(gen, sig uint64) {
	if c.m == nil || c.gen != gen || c.localSig != sig {
		c.gen = gen
		c.localSig = sig
		c.m = make(map[localRouteKey]localRoutePair)
	}
}

// reverseHops reverses a forward route's hops, since local BFS only yields the forward one.
func reverseHops(fwd []routing.Hop) []routing.Hop {
	rev := make([]routing.Hop, len(fwd))
	for i, h := range fwd {
		rev[len(fwd)-1-i] = routing.Hop{
			TpID: h.TpID,
			From: h.To,
			To:   h.From,
		}
	}
	return rev
}

// hopPath renders a hops list as "pk1→pk2→…→pkN" for log lines.
// Used to make BFS-found routes inspectable in the visor journal.
func hopPath(path []routing.Hop) string {
	if len(path) == 0 {
		return ""
	}
	out := path[0].From.String()
	for _, h := range path {
		out += "→" + h.To.String()
	}
	return out
}

// directHop returns a 1-hop route over a live non-setup transport to dst, if held.
func (r *router) directHop(src, dst cipher.PubKey) (routing.Hop, bool) {
	return r.directHopExcluding(src, dst, nil)
}

// directHopExcluding is directHop skipping excluded transports, so a direct mux can take the
// next one for its second leg.
func (r *router) directHopExcluding(src, dst cipher.PubKey, exclude []uuid.UUID) (routing.Hop, bool) {
	if r.tm == nil {
		return routing.Hop{}, false
	}
	// Pick the best of all live transports, not the first in map order.
	var best *transport.ManagedTransport
	r.tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp == nil || tp.Closed() || tp.Entry.Label == transport.LabelSetup {
			return true
		}
		if tp.Entry.RemoteEdge(src) != dst || slices.Contains(exclude, tp.Entry.ID) {
			return true
		}
		if best == nil || betterDirectTransport(tp, best) {
			best = tp
		}
		return true
	})
	if best == nil {
		return routing.Hop{}, false
	}
	return routing.Hop{TpID: best.Entry.ID, From: src, To: dst}, true
}

// betterDirectTransport orders by type preference, then throughput, then latency. Zero
// (unmeasured) never beats a measurement.
func betterDirectTransport(a, b *transport.ManagedTransport) bool {
	pa, pb := tptypes.TypePreference(a.Entry.Type), tptypes.TypePreference(b.Entry.Type)
	if pa != pb {
		return pa < pb
	}
	ta, tb := a.GetThroughputBps(), b.GetThroughputBps()
	if ta != tb {
		return ta > tb
	}
	la, lb := a.GetLatency(), b.GetLatency()
	if la != lb {
		if la <= 0 {
			return false
		}
		if lb <= 0 {
			return true
		}
		return la < lb
	}
	return false
}

// shortTpIDs renders transport IDs by their first 8 characters, for the dial
// decision trail.
func shortTpIDs(ids []uuid.UUID) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String()[:8])
	}
	return strings.Join(out, ",")
}

// firstHopsOf renders each candidate path's first-hop transport (8 chars) for
// the dial decision trail.
func firstHopsOf(paths [][]routing.Hop) string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if len(p) == 0 {
			out = append(out, "-")
			continue
		}
		out = append(out, p[0].TpID.String()[:8])
	}
	return strings.Join(out, ",")
}
