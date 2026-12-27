// Package api pkg/deployment/tpd/api/edge_response_cache.go c3-net-discovery
package api

import (
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// edgeRespCacheTTL is how long a marshaled /transports/edge:<PK> body is
// reused before recompute. /transports/edge is the second-busiest TPD read
// endpoint after /all-transports — ~1300 calls/5min, called by every visor
// on a frequent poll cadence to learn its own and peers' transports. The
// short TTL keeps the per-edge list fresh enough for routing decisions
// while collapsing identical repeat reads into a single Redis round-trip.
const edgeRespCacheTTL = 3 * time.Second

// edgeRespCache memoizes the marshaled JSON body (and a gzip copy) of the
// /transports/edge:<PK> response per edge PK, single-flighting the recompute
// on miss and serving a stale body if the recompute errors. Expired slots
// are swept opportunistically on every miss so the map size tracks the set
// of edges actively being queried rather than all edges ever seen.
type edgeRespCache struct {
	ttl   time.Duration
	now   func() time.Time
	mu    sync.Mutex
	slots map[cipher.PubKey]*respCacheSlot
	// computing holds the locks of the edges being read.
	computing map[cipher.PubKey]*edgeComputing
}

func newEdgeRespCache(ttl time.Duration) *edgeRespCache {
	if ttl <= 0 {
		ttl = edgeRespCacheTTL
	}
	return &edgeRespCache{ttl: ttl, now: time.Now, slots: map[cipher.PubKey]*respCacheSlot{}, computing: map[cipher.PubKey]*edgeComputing{}}
}

// edgeComputing is the lock of one edge while requests for it wait.
type edgeComputing struct {
	sync.Mutex
	waiting int
}

// edgeLock locks one edge, so a slow read of it holds up no other.
func (c *edgeRespCache) edgeLock(edge cipher.PubKey) (unlock func()) {
	c.mu.Lock()
	e := c.computing[edge]
	if e == nil {
		e = &edgeComputing{}
		c.computing[edge] = e
	}
	e.waiting++
	c.mu.Unlock()
	e.Lock()
	return func() {
		e.Unlock()
		c.mu.Lock()
		if e.waiting--; e.waiting == 0 {
			delete(c.computing, edge)
		}
		c.mu.Unlock()
	}
}

// body returns the marshaled JSON and its gzip-compressed form for the edge,
// recomputing via compute() at most once per TTL. The edge's lock is held across
// compute so concurrent misses for the same edge share a single recompute
// (single-flight). On compute error a still-cached (stale) body is returned
// when present; otherwise the error is propagated and nothing is cached.
func (c *edgeRespCache) body(edge cipher.PubKey, compute func() ([]byte, error)) (raw, gz []byte, err error) {
	unlock := c.edgeLock(edge)
	defer unlock()

	now := c.now()
	c.mu.Lock()
	slot := c.slots[edge]
	c.mu.Unlock()
	if slot != nil && now.Before(slot.expiresAt) {
		return slot.raw, slot.gz, nil
	}

	body, cerr := compute()
	if cerr != nil {
		if slot != nil { // stale-on-error
			return slot.raw, slot.gz, nil
		}
		return nil, nil, cerr
	}
	gzBody := gzipBytes(body)

	c.mu.Lock()
	defer c.mu.Unlock()

	// Sweep expired slots on miss: bounds memory at the active-edge set
	// rather than the all-time-queried set, at O(N) per miss where N is
	// small (one slot per recently-queried edge).
	for k, s := range c.slots {
		if now.After(s.expiresAt) {
			delete(c.slots, k)
		}
	}

	c.slots[edge] = &respCacheSlot{
		raw:       body,
		gz:        gzBody,
		expiresAt: now.Add(c.ttl),
	}
	return body, gzBody, nil
}
