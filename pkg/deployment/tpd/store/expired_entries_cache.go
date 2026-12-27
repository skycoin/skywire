// Package store pkg/deployment/tpd/store/expired_entries_cache.go c3-net-discovery
package store

import (
	"sync"
	"time"
)

// bwIndexTTL is how long one scanned day index is reused. Today and yesterday are always
// refetched, so only a newly expired transport can show late, by at most one TTL.
const bwIndexTTL = 5 * time.Minute

// bwIndexCache memoizes the day index without the registered filter. Callers apply that fresh
// so a transport that just registered is never reported expired.
type bwIndexCache struct {
	mu  sync.Mutex
	ttl time.Duration
	ix  *bwDayIndex
}

func newBWIndexCache(ttl time.Duration) *bwIndexCache {
	if ttl <= 0 {
		ttl = bwIndexTTL
	}
	return &bwIndexCache{ttl: ttl}
}

// get returns the cached index if present and unexpired.
func (c *bwIndexCache) get() (*bwDayIndex, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ix == nil || time.Since(c.ix.scannedAt) > c.ttl {
		return nil, false
	}
	return c.ix, true
}

// peek returns the cached index, even stale, or nil. That is safe for skipping absent keys
// because fetchDays always includes today and yesterday.
func (c *bwIndexCache) peek() *bwDayIndex {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ix
}

func (c *bwIndexCache) put(ix *bwDayIndex) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ix = ix
}
