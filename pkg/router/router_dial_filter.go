// Package router pkg/router/router_dial_filter.go c2-net-routing
package router

import (
	"errors"
	"net"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// filterDisjointFirstHop drops paths whose first hop uses an excluded transport, which the
// finder ignores. It may return empty.
func filterDisjointFirstHop(cands [][]routing.Hop, excludeTpIDs []uuid.UUID) [][]routing.Hop {
	if len(cands) == 0 || len(excludeTpIDs) == 0 {
		return cands
	}
	excl := make(map[uuid.UUID]struct{}, len(excludeTpIDs))
	for _, id := range excludeTpIDs {
		excl[id] = struct{}{}
	}
	out := make([][]routing.Hop, 0, len(cands))
	for _, hops := range cands {
		if len(hops) == 0 {
			continue
		}
		if _, bad := excl[hops[0].TpID]; bad {
			continue
		}
		out = append(out, hops)
	}
	return out
}

// filterDisjointFirstHopPeer drops first hops to a sibling's peer or IP, since one peer has
// several transports on the same link. May return empty.
func (r *router) filterDisjointFirstHopPeer(cands [][]routing.Hop, peers []cipher.PubKey, ips []string) [][]routing.Hop {
	if len(cands) == 0 || (len(peers) == 0 && len(ips) == 0) {
		return cands
	}
	exclPK := make(map[cipher.PubKey]struct{}, len(peers))
	for _, pk := range peers {
		exclPK[pk] = struct{}{}
	}
	exclIP := make(map[string]struct{}, len(ips))
	for _, ip := range ips {
		exclIP[ip] = struct{}{}
	}
	out := make([][]routing.Hop, 0, len(cands))
	for _, hops := range cands {
		if len(hops) == 0 {
			continue
		}
		if _, bad := exclPK[hops[0].To]; bad {
			continue
		}
		if len(exclIP) > 0 && r.tm != nil {
			if tp := r.tm.Transport(hops[0].TpID); tp != nil {
				if ip := tp.RemoteIP(); ip != "" {
					if _, bad := exclIP[ip]; bad {
						continue
					}
				}
			}
		}
		out = append(out, hops)
	}
	return out
}

// filterLANFirstHops splits off candidates whose first hop is a LAN neighbor, which shares
// our uplink (#4253, routing.exclude_same_lan_hops).
func (r *router) filterLANFirstHops(cands [][]routing.Hop) (keep, dropped [][]routing.Hop) {
	if len(cands) == 0 {
		return cands, nil
	}
	lan := r.sameLANExcludedPKs()
	if len(lan) == 0 {
		return cands, nil
	}
	excl := make(map[cipher.PubKey]struct{}, len(lan))
	for _, pk := range lan {
		excl[pk] = struct{}{}
	}
	keep = make([][]routing.Hop, 0, len(cands))
	for _, hops := range cands {
		if len(hops) == 0 {
			continue
		}
		if _, bad := excl[hops[0].To]; bad {
			dropped = append(dropped, hops)
			continue
		}
		keep = append(keep, hops)
	}
	return keep, dropped
}

// distinctPKs counts distinct keys, since sibling exclusion lists repeat a hop once per
// tunnel and length would overstate diversity.
func distinctPKs(pks []cipher.PubKey) int {
	if len(pks) == 0 {
		return 0
	}
	seen := make(map[cipher.PubKey]struct{}, len(pks))
	for _, pk := range pks {
		seen[pk] = struct{}{}
	}
	return len(seen)
}

// pathIntermediates returns the PKs strictly between source and destination, none for a
// direct path.
func pathIntermediates(hops []routing.Hop) []cipher.PubKey {
	if len(hops) < 2 {
		return nil
	}
	out := make([]cipher.PubKey, 0, len(hops)-1)
	for _, h := range hops[:len(hops)-1] {
		out = append(out, h.To)
	}
	return out
}

// filterDistinctIntermediate keeps paths with an intermediate no sibling holds, since a
// reused first hop otherwise repeats the whole path.
func filterDistinctIntermediate(cands [][]routing.Hop, held []cipher.PubKey) [][]routing.Hop {
	if len(cands) == 0 {
		return cands
	}
	heldSet := make(map[cipher.PubKey]struct{}, len(held))
	for _, pk := range held {
		heldSet[pk] = struct{}{}
	}
	keep := make([][]routing.Hop, 0, len(cands))
	for _, hops := range cands {
		fresh := false
		for _, pk := range pathIntermediates(hops) {
			if _, taken := heldSet[pk]; !taken {
				fresh = true
				break
			}
		}
		if fresh {
			keep = append(keep, hops)
		}
	}
	return keep
}

// freeFirstHops is the one first-hop admission test for diversify dials, so every selector
// agrees. Free means no sibling holds its transport, peer or IP.
func (r *router) freeFirstHops(cands [][]routing.Hop, opts *DialOptions) [][]routing.Hop {
	if opts == nil {
		return cands
	}
	// Always drop routes that just died without carrying a byte, or the pool re-picks them
	// (dead_route_cache.go).
	cands = r.filterDeadRoutes(cands, opts)

	free := filterDisjointFirstHop(cands, opts.ExcludeTransportIDs)
	free = r.filterDisjointFirstHopPeer(free, opts.ExcludeFirstHopPeers, opts.ExcludeFirstHopIPs)

	// Never share a first hop unless pool.allow_duplicate_route is on. Then past
	// setup.first_hop_filter_max distinct held hops, rank used ones last instead of refusing.
	held := distinctPKs(opts.ExcludeFirstHopPeers)
	if len(free) > 0 || held < SetupFirstHopFilterMax() {
		return free
	}
	if !routersettings.PoolAllowDuplicateRoute.Bool() {
		opts.note("no free first hop among %d candidate(s) with %d held; settling (pool.allow_duplicate_route is off)", len(cands), held)
		return nil
	}

	// A reused first hop is offered only with a new intermediate, else it is the same path.
	reused := filterDistinctIntermediate(cands, opts.ExcludeIntermediatePKs)
	if len(reused) == 0 {
		opts.note("first-hop diversity relaxed: %d held first hops, but no reused-hop candidate adds a distinct intermediate; settling", held)
		return nil
	}
	opts.note("first-hop diversity relaxed: %d held first hops, offering %d reused one(s) with a distinct intermediate", held, len(reused))
	return reused
}

// firstHopExcluded reports whether one path's first hop is taken by transport, peer or IP,
// to confirm a fallback route is disjoint.
func (r *router) firstHopExcluded(hops []routing.Hop, opts *DialOptions) bool {
	if len(hops) == 0 || opts == nil {
		return false
	}
	return len(r.freeFirstHops([][]routing.Hop{hops}, opts)) == 0
}

// firstHopTransportExcluded reports whether the first hop uses an excluded transport, to
// confirm a local-calc route is disjoint.
func firstHopTransportExcluded(hops []routing.Hop, excludeTpIDs []uuid.UUID) bool {
	if len(hops) == 0 {
		return false
	}
	return slices.Contains(excludeTpIDs, hops[0].TpID)
}

// rejectExcludedTypes drops any route, single or multihop, using an excluded transport type
// (case-insensitive). Empty exclude or nil typeFor is a no-op.
func rejectExcludedTypes(paths [][]routing.Hop, typeFor func(uuid.UUID) string, exclude []string) [][]routing.Hop {
	if len(paths) == 0 || typeFor == nil || len(exclude) == 0 {
		return paths
	}
	excl := make(map[string]struct{}, len(exclude))
	for _, e := range exclude {
		if t := strings.ToLower(strings.TrimSpace(e)); t != "" {
			excl[t] = struct{}{}
		}
	}
	if len(excl) == 0 {
		return paths
	}
	out := make([][]routing.Hop, 0, len(paths))
	for _, p := range paths {
		drop := false
		for _, h := range p {
			if _, bad := excl[strings.ToLower(typeFor(h.TpID))]; bad {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, p)
		}
	}
	return out
}

func rejectDMSGMultihop(paths [][]routing.Hop, typeFor func(uuid.UUID) string) [][]routing.Hop {
	if len(paths) == 0 || typeFor == nil {
		return paths
	}
	anyDropped := false
	for _, p := range paths {
		if len(p) <= 1 {
			continue
		}
		for _, h := range p {
			if typeFor(h.TpID) == "dmsg" {
				anyDropped = true
				break
			}
		}
		if anyDropped {
			break
		}
	}
	if !anyDropped {
		return paths
	}
	out := make([][]routing.Hop, 0, len(paths))
	for _, p := range paths {
		if len(p) > 1 {
			drop := false
			for _, h := range p {
				if typeFor(h.TpID) == "dmsg" {
					drop = true
					break
				}
			}
			if drop {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

// pathTouchesIntermediate reports whether any intermediate (not source or destination) is in
// the exclude set.
func pathTouchesIntermediate(path []routing.Hop, exclude map[cipher.PubKey]struct{}) bool {
	if len(path) == 0 {
		return false
	}
	// Intermediates are the To of every hop but the last.
	for i := 0; i < len(path)-1; i++ {
		if _, hit := exclude[path[i].To]; hit {
			return true
		}
	}
	return false
}

// intermediatesOfHops returns the forward path's intermediates excluding lPK and rPK, empty
// for 1 hop.
func intermediatesOfHops(hops []routing.Hop, src, dst cipher.PubKey) []cipher.PubKey {
	if len(hops) <= 1 {
		return nil
	}
	out := make([]cipher.PubKey, 0, len(hops)-1)
	for i := 0; i < len(hops)-1; i++ {
		pk := hops[i].To
		if pk == src || pk == dst {
			continue
		}
		out = append(out, pk)
	}
	return out
}

// intermediatesOfRouteGroup returns intermediates from the group's registered transports,
// seeding the DisjointMux excludes.
func intermediatesOfRouteGroup(nrg *NoiseRouteGroup, src, dst cipher.PubKey) []cipher.PubKey {
	if nrg == nil {
		return nil
	}
	nrg.rg.mu.Lock()
	defer nrg.rg.mu.Unlock()
	var out []cipher.PubKey
	for _, lg := range nrg.rg.legs {
		tp := lg.tp
		if tp == nil {
			continue
		}
		// Add the transport's non-self edge unless it is the destination.
		for _, pk := range tp.Entry.Edges {
			if pk == src || pk == dst {
				continue
			}
			out = append(out, pk)
		}
	}
	return out
}

// siblingRouteGroupExclusions returns first hops and intermediates of groups to rPK:rPort
// (receive-side descriptor). It reads transports without r.mx held.
func (r *router) siblingRouteGroupExclusions(lPK, rPK cipher.PubKey, rPort routing.Port) (ids []uuid.UUID, pks []cipher.PubKey, peers []cipher.PubKey, ips []string, count int) {
	r.mx.Lock()
	var siblings []*NoiseRouteGroup
	for desc, nrg := range r.rgsNs {
		if nrg == nil {
			continue
		}
		if desc.SrcPK() == rPK && desc.SrcPort() == rPort {
			siblings = append(siblings, nrg)
		}
	}
	r.mx.Unlock()

	count = len(siblings)
	for _, nrg := range siblings {
		nrg.rg.mu.Lock()
		for _, lg := range nrg.rg.legs {
			tp := lg.tp
			if tp == nil {
				continue
			}
			ids = append(ids, tp.Entry.ID)
			// Exclude the peer and its IP too, since its other transports ride the same link.
			if peer := tp.Entry.RemoteEdge(lPK); peer != lPK {
				peers = append(peers, peer)
			}
			if ip := tp.RemoteIP(); ip != "" {
				ips = append(ips, ip)
			}
		}
		nrg.rg.mu.Unlock()
		pks = append(pks, intermediatesOfRouteGroup(nrg, lPK, rPK)...)
	}
	return ids, pks, peers, ips, count
}

// extractFailedIntermediatePK returns the DialError's PK only if it is an intermediate, so
// retries can route around it (#2746, #2750).
func extractFailedIntermediatePK(err error, src, dst cipher.PubKey) (cipher.PubKey, bool) {
	if err == nil {
		return cipher.PubKey{}, false
	}
	var de *DialError
	if !errors.As(err, &de) {
		return cipher.PubKey{}, false
	}
	failed := de.PK
	if failed == src || failed == dst {
		return cipher.PubKey{}, false
	}
	return failed, true
}

// appendExcludeIntermediate adds pk to ExcludeIntermediatePKs, mutating opts in place,
// which retry loops rely on. It never returns nil.
func appendExcludeIntermediate(opts *DialOptions, pk cipher.PubKey) *DialOptions {
	if opts == nil {
		opts = DefaultDialOptions()
	}
	if slices.Contains(opts.ExcludeIntermediatePKs, pk) {
		return opts
	}
	opts.ExcludeIntermediatePKs = append(opts.ExcludeIntermediatePKs, pk)
	return opts
}

// sameLANExcludedPKs returns same-LAN peers to bar as intermediates, nil if
// ExcludeSameLANHops is off (transport.Manager.SameLANPeers).
func (r *router) sameLANExcludedPKs() []cipher.PubKey {
	if r.sameLANPeersFn != nil {
		return r.sameLANPeersFn()
	}
	if r.conf == nil || !r.conf.ExcludeSameLANHops || r.tm == nil {
		return nil
	}
	var self net.IP
	if r.conf.SelfPublicIP != nil {
		self = r.conf.SelfPublicIP()
	}
	return r.tm.SameLANPeers(self)
}

// isSameLANDest reports whether dst is on our LAN, for the destination mux decision.
// It ignores ExcludeSameLANHops.
func (r *router) isSameLANDest(dst cipher.PubKey) bool {
	if r.tm == nil {
		return false
	}
	var self net.IP
	if r.conf != nil && r.conf.SelfPublicIP != nil {
		self = r.conf.SelfPublicIP()
	}
	return slices.Contains(r.tm.SameLANPeers(self), dst)
}

// appendUniquePKs appends every pk in add that is not already in base,
// preserving order. Nil-safe on both arguments.
func appendUniquePKs(base, add []cipher.PubKey) []cipher.PubKey {
	if len(add) == 0 {
		return base
	}
	seen := make(map[cipher.PubKey]struct{}, len(base))
	for _, pk := range base {
		seen[pk] = struct{}{}
	}
	for _, pk := range add {
		if _, ok := seen[pk]; !ok {
			base = append(base, pk)
			seen[pk] = struct{}{}
		}
	}
	return base
}

// intermediatePKsOfPath returns the distinct intermediates of a forward path (nil if
// direct), to exclude a dead route's hops.
func intermediatePKsOfPath(hops []routing.Hop, src, dst cipher.PubKey) []cipher.PubKey {
	seen := make(map[cipher.PubKey]struct{}, len(hops))
	var out []cipher.PubKey
	for _, h := range hops {
		pk := h.To
		if pk == src || pk == dst {
			continue
		}
		if _, ok := seen[pk]; ok {
			continue
		}
		seen[pk] = struct{}{}
		out = append(out, pk)
	}
	return out
}

// routeIntermediates is like intermediatePKsOfPath but checks both ends of every hop, so
// disjointness does not depend on a well-formed route.
func routeIntermediates(fwd []routing.Hop, src, dst cipher.PubKey) []cipher.PubKey {
	seen := make(map[cipher.PubKey]struct{}, 2*len(fwd))
	var out []cipher.PubKey
	add := func(pk cipher.PubKey) {
		if pk == src || pk == dst || pk == (cipher.PubKey{}) {
			return
		}
		if _, ok := seen[pk]; ok {
			return
		}
		seen[pk] = struct{}{}
		out = append(out, pk)
	}
	for _, h := range fwd {
		add(h.From)
		add(h.To)
	}
	return out
}

// hasLoop reports whether a forward chain visits a visor twice, which could loop traffic
// undetected.
func hasLoop(fwd []routing.Hop) bool {
	if len(fwd) == 0 {
		return false
	}
	seen := make(map[cipher.PubKey]struct{}, len(fwd)+1)
	seen[fwd[0].From] = struct{}{}
	for _, h := range fwd {
		if _, ok := seen[h.To]; ok {
			return true
		}
		seen[h.To] = struct{}{}
	}
	return false
}

// disjointFrom reports whether cand shares no PK with used. An empty direct leg is disjoint.
func disjointFrom(cand, used []cipher.PubKey) bool {
	if len(cand) == 0 || len(used) == 0 {
		return true
	}
	set := make(map[cipher.PubKey]struct{}, len(used))
	for _, pk := range used {
		set[pk] = struct{}{}
	}
	for _, pk := range cand {
		if _, ok := set[pk]; ok {
			return false
		}
	}
	return true
}
