// Package router pkg/router/parallel_route_config.go c2-net-routing
//
// Parallel route setup parts that every build needs, including plain TinyGo. Keep
// route-setup-only symbols out of this file.
package router

import (
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

const (
	// defaultParallelRouteSetup is how many candidates race when routing.parallel_route_setup is
	// unset.
	defaultParallelRouteSetup = 3
	// maxParallelRouteSetup bounds the fan-out so a misconfigured value can't
	// flood the route-setup control plane with concurrent reservations.
	maxParallelRouteSetup = 5
)

// suspectHopCache marks intermediates that just failed setup, so the next dial ranks them
// lower. Global and TTL bounded. #4063 has a per-destination one.
type suspectHopCache struct {
	mu  sync.Mutex
	ttl time.Duration
	m   map[cipher.PubKey]time.Time // intermediate PK -> penalized-until
}

func newSuspectHopCache(ttl time.Duration) *suspectHopCache {
	if ttl <= 0 {
		ttl = handshakeAwaitTimeout
	}
	return &suspectHopCache{ttl: ttl, m: make(map[cipher.PubKey]time.Time)}
}

// arm marks a single intermediate PK suspect until now+ttl.
func (c *suspectHopCache) arm(pk cipher.PubKey) {
	if c == nil || pk.Null() {
		return
	}
	c.mu.Lock()
	c.m[pk] = time.Now().Add(c.ttl)
	c.mu.Unlock()
}

// armAll marks every PK in pks suspect. No-op on nil/empty.
func (c *suspectHopCache) armAll(pks []cipher.PubKey) {
	if c == nil || len(pks) == 0 {
		return
	}
	until := time.Now().Add(c.ttl)
	c.mu.Lock()
	for _, pk := range pks {
		if !pk.Null() {
			c.m[pk] = until
		}
	}
	c.mu.Unlock()
}

// isSuspect reports whether pk is currently penalized (and lazily evicts it
// once its TTL has passed so the map does not grow unbounded).
func (c *suspectHopCache) isSuspect(pk cipher.PubKey, now time.Time) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.m[pk]
	if !ok {
		return false
	}
	if now.After(until) {
		delete(c.m, pk)
		return false
	}
	return true
}
