// Package router pkg/router/dial_first_hop_holds.go c2-net-routing
//
// Package router in-flight first-hop claims, so concurrent diversify dials to one exit do
// not all pick the same first hop (#5125).
package router

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// dialFirstHopHold is one in-flight dial's claim on a transport, its peer and the peer's IP,
// which catches one host behind two public keys.
type dialFirstHopHold struct {
	tpID uuid.UUID
	peer cipher.PubKey
	ip   string
	// from is the LOCAL edge of the first hop — this visor. Only used to ask
	// siblingRouteGroupExclusions which edge of a sibling's transport is the peer.
	from cipher.PubKey
}

// dialFirstHopHolds holds the claims keyed by exit PK and port. The zero value is ready.
type dialFirstHopHolds struct {
	mu     sync.Mutex
	held   map[string]map[uint64]dialFirstHopHold
	nextID uint64
}

// dialDstKey names the destination a set of claims belongs to. It matches the
// (rPK, rPort) pair siblingRouteGroupExclusions scans the route groups for.
func dialDstKey(rPK cipher.PubKey, rPort routing.Port) string {
	return fmt.Sprintf("%s:%d", rPK.Hex(), rPort)
}

// exclusions reports the first hops in-flight dials to dst have claimed, in the
// shape DialOptions carries them.
func (h *dialFirstHopHolds) exclusions(dst string) (ids []uuid.UUID, peers []cipher.PubKey, ips []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, hold := range h.held[dst] {
		ids = append(ids, hold.tpID)
		var zero cipher.PubKey
		if hold.peer != zero {
			peers = append(peers, hold.peer)
		}
		if hold.ip != "" {
			ips = append(ips, hold.ip)
		}
	}
	return ids, peers, ips
}

// claim reserves hold for dst unless another dial holds its transport, peer or IP, testing
// and inserting under one lock. The release func is safe to call twice.
func (h *dialFirstHopHolds) claim(dst string, hold dialFirstHopHold) (func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	var zero cipher.PubKey
	for _, other := range h.held[dst] {
		if other.tpID == hold.tpID {
			return nil, false
		}
		if hold.peer != zero && other.peer == hold.peer {
			return nil, false
		}
		if hold.ip != "" && other.ip == hold.ip {
			return nil, false
		}
	}

	if h.held == nil {
		h.held = make(map[string]map[uint64]dialFirstHopHold)
	}
	if h.held[dst] == nil {
		h.held[dst] = make(map[uint64]dialFirstHopHold)
	}
	h.nextID++
	id := h.nextID
	h.held[dst][id] = hold

	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.held[dst], id)
			if len(h.held[dst]) == 0 {
				delete(h.held, dst)
			}
		})
	}, true
}

// inFlightFirstHopExclusions returns the first hops of dials now setting up to (rPK, rPort),
// to feed into a diversify dial's DialOptions.
func (r *router) inFlightFirstHopExclusions(rPK cipher.PubKey, rPort routing.Port) (ids []uuid.UUID, peers []cipher.PubKey, ips []string) {
	return r.firstHopHolds.exclusions(dialDstKey(rPK, rPort))
}

// siblingHoldsFirstHop checks live route groups at claim time, since a sibling may register
// and release its claim after this dial took its exclusion snapshot (#5133).
func (r *router) siblingHoldsFirstHop(rPK cipher.PubKey, rPort routing.Port, hold dialFirstHopHold) bool {
	ids, _, peers, ips, count := r.siblingRouteGroupExclusions(hold.from, rPK, rPort)
	if count == 0 {
		return false
	}
	if slices.Contains(ids, hold.tpID) {
		return true
	}
	var zero cipher.PubKey
	if hold.peer != zero {
		if slices.Contains(peers, hold.peer) {
			return true
		}
	}
	if hold.ip != "" {
		if slices.Contains(ips, hold.ip) {
			return true
		}
	}
	return false
}

// claimFirstHop reserves the first hop of hops for a dial. An empty path claims nothing and
// succeeds.
func (r *router) claimFirstHop(rPK cipher.PubKey, rPort routing.Port, hops []routing.Hop) (func(), bool) {
	if len(hops) == 0 {
		return func() {}, true
	}
	hold := dialFirstHopHold{tpID: hops[0].TpID, peer: hops[0].To, from: hops[0].From}
	if r.tm != nil {
		if tp := r.tm.Transport(hops[0].TpID); tp != nil {
			hold.ip = tp.RemoteIP()
		}
	}
	// Check live groups first, since the caller's snapshot may be stale.
	if r.siblingHoldsFirstHop(rPK, rPort, hold) {
		return nil, false
	}
	return r.firstHopHolds.claim(dialDstKey(rPK, rPort), hold)
}

// maxFirstHopClaimLosses bounds the re-picks one dial makes after losing a
// first-hop claim. A lost claim is contention, not a failed route.
const maxFirstHopClaimLosses = 16

// errFirstHopClaimContention is a dial that kept losing first-hop claims to
// its siblings. It is retryable, unlike ErrNoDisjointFirstHop.
var errFirstHopClaimContention = errors.New("first-hop claims kept colliding with sibling dials")

// excludeHeldFirstHops refreshes opts after a lost claim with every first hop
// held now, in flight or live, and with the lost hop's transport, peer and IP.
func (r *router) excludeHeldFirstHops(lPK, rPK cipher.PubKey, rPort routing.Port, lost []routing.Hop, opts *DialOptions) {
	if opts == nil || len(lost) == 0 {
		return
	}
	opts.ExcludeTransportIDs = appendMissing(opts.ExcludeTransportIDs, lost[0].TpID)
	opts.ExcludeFirstHopPeers = appendMissing(opts.ExcludeFirstHopPeers, lost[0].To)
	if r.tm != nil {
		if tp := r.tm.Transport(lost[0].TpID); tp != nil && tp.RemoteIP() != "" {
			opts.ExcludeFirstHopIPs = appendMissing(opts.ExcludeFirstHopIPs, tp.RemoteIP())
		}
	}
	ids, peers, ips := r.inFlightFirstHopExclusions(rPK, rPort)
	opts.ExcludeTransportIDs = appendMissing(opts.ExcludeTransportIDs, ids...)
	opts.ExcludeFirstHopPeers = appendMissing(opts.ExcludeFirstHopPeers, peers...)
	opts.ExcludeFirstHopIPs = appendMissing(opts.ExcludeFirstHopIPs, ips...)
	if ids, pks, peers, ips, count := r.siblingRouteGroupExclusions(lPK, rPK, rPort); count > 0 {
		opts.ExcludeTransportIDs = appendMissing(opts.ExcludeTransportIDs, ids...)
		opts.ExcludeIntermediatePKs = appendMissing(opts.ExcludeIntermediatePKs, pks...)
		opts.ExcludeFirstHopPeers = appendMissing(opts.ExcludeFirstHopPeers, peers...)
		opts.ExcludeFirstHopIPs = appendMissing(opts.ExcludeFirstHopIPs, ips...)
	}
}

func appendMissing[T comparable](s []T, vs ...T) []T {
	for _, v := range vs {
		if !slices.Contains(s, v) {
			s = append(s, v)
		}
	}
	return s
}
