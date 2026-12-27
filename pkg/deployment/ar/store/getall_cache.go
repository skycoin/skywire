// Package store pkg/deployment/ar/store/getall_cache.go c3-net-discovery
package store

import (
	"sync"
	"time"

	types "github.com/skycoin/skywire/pkg/transport/types"
)

// getAllCache memoizes GetAll per netType for a short TTL to avoid repeated Redis SCANs.
// It is never invalidated, so new visors can appear up to TTL late.
type getAllCache struct {
	mu  sync.RWMutex
	ttl time.Duration

	stcpr getAllCacheEntry
	sudph getAllCacheEntry
}

type getAllCacheEntry struct {
	pks    []string
	expiry time.Time
}

const defaultGetAllCacheTTL = 5 * time.Second

func newGetAllCache(ttl time.Duration) *getAllCache {
	if ttl <= 0 {
		ttl = defaultGetAllCacheTTL
	}
	return &getAllCache{ttl: ttl}
}

// Get returns the cached, unexpired list for netType. It is the cache's own backing
// array, so callers must not modify it.
func (c *getAllCache) Get(netType types.Type) ([]string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.slot(netType)
	if e.pks == nil || time.Now().After(e.expiry) {
		return nil, false
	}
	return e.pks, true
}

// Put stores pks for netType with the cache's configured TTL.
func (c *getAllCache) Put(netType types.Type, pks []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := getAllCacheEntry{pks: pks, expiry: time.Now().Add(c.ttl)}
	switch netType {
	case types.STCPR:
		c.stcpr = e
	case types.SUDPH:
		c.sudph = e
	}
}

func (c *getAllCache) slot(netType types.Type) getAllCacheEntry {
	switch netType {
	case types.STCPR:
		return c.stcpr
	case types.SUDPH:
		return c.sudph
	}
	return getAllCacheEntry{}
}
