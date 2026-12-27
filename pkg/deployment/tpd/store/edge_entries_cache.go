// Package store pkg/deployment/tpd/store/edge_entries_cache.go c3-net-discovery
package store

import (
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
)

// edgeEntriesCache memoizes entries by edge key. Every register and deregister must Invalidate
// each touched edge, because the TTL is only a backstop.
type edgeEntriesCache struct {
	mu    sync.RWMutex
	cap   int
	ttl   time.Duration
	items map[cipher.PubKey]edgeCacheEntry
}

type edgeCacheEntry struct {
	entries []*transport.Entry
	expiry  time.Time
}

const (
	defaultEdgeEntriesCacheCap = 4096
	defaultEdgeEntriesCacheTTL = 5 * time.Second
)

func newEdgeEntriesCache(cap int, ttl time.Duration) *edgeEntriesCache {
	if cap <= 0 {
		cap = defaultEdgeEntriesCacheCap
	}
	if ttl <= 0 {
		ttl = defaultEdgeEntriesCacheTTL
	}
	return &edgeEntriesCache{
		cap:   cap,
		ttl:   ttl,
		items: make(map[cipher.PubKey]edgeCacheEntry, cap),
	}
}

// Get returns the unexpired cached entries for an edge.
// The slice is the cache's own, so callers must not modify it.
func (c *edgeEntriesCache) Get(pk cipher.PubKey) ([]*transport.Entry, bool) {
	c.mu.RLock()
	e, ok := c.items[pk]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expiry) {
		return nil, false
	}
	return e.entries, true
}

// Put stores entries for an edge with the cache TTL. Eviction at capacity is random since the
// cache is only a speed aid.
func (c *edgeEntriesCache) Put(pk cipher.PubKey, entries []*transport.Entry) {
	c.mu.Lock()
	if len(c.items) >= c.cap {
		for k := range c.items {
			delete(c.items, k)
			break
		}
	}
	c.items[pk] = edgeCacheEntry{
		entries: entries,
		expiry:  time.Now().Add(c.ttl),
	}
	c.mu.Unlock()
}

// Invalidate drops the entries for the given edges. Mutators call it for every touched edge
// before mirrorEdges runs.
func (c *edgeEntriesCache) Invalidate(pks ...cipher.PubKey) {
	if len(pks) == 0 {
		return
	}
	c.mu.Lock()
	for _, pk := range pks {
		delete(c.items, pk)
	}
	c.mu.Unlock()
}
