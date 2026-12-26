// Package store pkg/dmsg/discovery/store/entry_cache.go c1-net-dmsg
package store

import (
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// entryCache is a short TTL cache in front of Redis for entry lookups. Writes invalidate
// it, and misses are not cached.
type entryCache struct {
	mu    sync.RWMutex
	items map[cipher.PubKey]entryCacheItem
	max   int
	ttl   time.Duration
}

type entryCacheItem struct {
	entry *disc.Entry
	exp   time.Time
}

func newEntryCache(max int, ttl time.Duration) *entryCache {
	return &entryCache{
		items: make(map[cipher.PubKey]entryCacheItem, max),
		max:   max,
		ttl:   ttl,
	}
}

// get returns the cached entry and true iff it exists and is within TTL.
func (c *entryCache) get(pk cipher.PubKey) (*disc.Entry, bool) {
	c.mu.RLock()
	it, ok := c.items[pk]
	c.mu.RUnlock()
	if !ok || time.Now().After(it.exp) {
		return nil, false
	}
	return it.entry, true
}

// set stores the entry. At capacity it drops expired items, else one arbitrary entry, which
// avoids a full LRU.
func (c *entryCache) set(pk cipher.PubKey, entry *disc.Entry) {
	if entry == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.items[pk]; !exists && len(c.items) >= c.max {
		now := time.Now()
		evicted := false
		for k, v := range c.items {
			if now.After(v.exp) {
				delete(c.items, k)
				evicted = true
			}
		}
		if !evicted {
			for k := range c.items {
				delete(c.items, k)
				break
			}
		}
	}
	c.items[pk] = entryCacheItem{entry: entry, exp: time.Now().Add(c.ttl)}
}

// invalidate drops the cached entry for pk, if any.
func (c *entryCache) invalidate(pk cipher.PubKey) {
	c.mu.Lock()
	delete(c.items, pk)
	c.mu.Unlock()
}
