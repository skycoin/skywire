// Package api pkg/deployment/tpd/api/edge_response_cache.go c3-net-discovery
package api

import (
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// edgeRespCacheTTL is how long a /transports/edge:<PK> body is reused. It is short for
// routing freshness but collapses repeated polls from visors.
const edgeRespCacheTTL = 3 * time.Second

// edgeRespCache memoizes the JSON and gzip body of /transports/edge:<PK>, single-flighted
// and stale on error. Expired slots are swept on each miss.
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

// body returns the edge's JSON and gzip, computing at most once per TTL under the edge's
// lock. On error it returns any stale body, else the error, caching nothing.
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

	// Sweep expired slots on miss, so memory follows the active edges.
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
