// Package router pkg/router/oracle_plan_cache.go c2-net-routing
//
// One destination-transport query per fill, cached (warm.plan_ttl), with advisory claims
// (setup.plan_claim_ttl) so concurrent dials take distinct intermediates.
package router

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
)

// oraclePlanSet is one exit's ranked candidate set plus the claims against it.
type oraclePlanSet struct {
	legs   []twoHopLeg
	filled time.Time
	// claims maps a leg's first-hop transport ID, which sibling tunnels must not share, to its
	// claim time.
	claims map[uuid.UUID]time.Time
}

// oraclePlanCache is the visor-level singleflight + claim ledger over the
// RSN-oracle's candidate sets. Concurrent-safe; one instance per router.
type oraclePlanCache struct {
	mu   sync.Mutex
	sets map[batchKey]*oraclePlanSet
	// firstHops is the distinct first hops in each destination's last set. It does not expire.
	firstHops map[cipher.PubKey]int
	// countedAt is when each destination's count was last fetched or a refresh
	// of it was started, so one refresh runs per pool.bound_refresh.
	countedAt map[cipher.PubKey]time.Time
	// fullBound is the count before any dial's exclusions (noteRouteBound).
	fullBound map[cipher.PubKey]int
	inflight  map[batchKey]chan struct{}
	now       func() time.Time

	// metrics (read via stats(); never gate behavior)
	queries uint64 // oracle queries actually issued
	shared  uint64 // queries a caller waited on instead of issuing
	hits    uint64 // served from a fresh cached set
	claimed uint64 // legs handed out under a claim
	crowded uint64 // callers that found every candidate claimed
}

func newOraclePlanCache() *oraclePlanCache {
	return &oraclePlanCache{
		sets:      make(map[batchKey]*oraclePlanSet),
		firstHops: make(map[cipher.PubKey]int),
		countedAt: make(map[cipher.PubKey]time.Time),
		fullBound: make(map[cipher.PubKey]int),
		inflight:  make(map[batchKey]chan struct{}),
		now:       time.Now,
	}
}

// legsFor returns the ranked set for (src, dst) with one fetch across concurrent callers,
// run on the first caller's ctx.
func (c *oraclePlanCache) legsFor(ctx context.Context, src, dst cipher.PubKey, fetch func(context.Context) ([]twoHopLeg, error)) ([]twoHopLeg, error) {
	if c == nil {
		return fetch(ctx)
	}
	key := batchKey{src: src, dst: dst}
	ttl := WarmPlanTTL()

	// waited counts this caller as shared, not also as a cache hit.
	waited := false
	for {
		c.mu.Lock()
		if s := c.sets[key]; s != nil && c.now().Sub(s.filled) <= ttl {
			if !waited {
				c.hits++
			}
			legs := s.legs
			c.mu.Unlock()
			return legs, nil
		}
		if wait, busy := c.inflight[key]; busy {
			c.shared++
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait:
				waited = true
				continue // the fetch finished; re-read the set (or retry on its failure)
			}
		}
		done := make(chan struct{})
		c.inflight[key] = done
		c.queries++
		c.mu.Unlock()

		legs, err := fetch(ctx)

		c.mu.Lock()
		delete(c.inflight, key)
		if err == nil {
			c.forgetExpiredLocked(ttl)
			c.sets[key] = &oraclePlanSet{
				legs:   legs,
				filled: c.now(),
				claims: make(map[uuid.UUID]time.Time, len(legs)),
			}
			c.firstHops[key.dst] = distinctFirstHops(legs)
			c.countedAt[key.dst] = c.now()
		}
		c.mu.Unlock()
		close(done)
		return legs, err
	}
}

// forgetExpiredLocked drops the sets that are too old to serve and hold no
// live claim. The counts per destination stay.
func (c *oraclePlanCache) forgetExpiredLocked(ttl time.Duration) {
	now := c.now()
	keep := max(ttl, SetupPlanClaimTTL())
	for key, s := range c.sets {
		if now.Sub(s.filled) <= keep {
			continue
		}
		claimed := false
		for _, at := range s.claims {
			claimed = claimed || now.Sub(at) <= keep
		}
		if !claimed {
			delete(c.sets, key)
		}
	}
}

// claim returns the best unclaimed eligible leg (eligible may be nil). ok=false means all are
// claimed, so use your own best.
func (c *oraclePlanCache) claim(src, dst cipher.PubKey, legs []twoHopLeg, eligible func(twoHopLeg) bool) (twoHopLeg, bool) {
	if c == nil || len(legs) == 0 {
		return twoHopLeg{}, false
	}
	key := batchKey{src: src, dst: dst}
	ttl := SetupPlanClaimTTL()

	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sets[key]
	if s == nil {
		s = &oraclePlanSet{legs: legs, filled: c.now(), claims: make(map[uuid.UUID]time.Time, len(legs))}
		c.sets[key] = s
	}
	now := c.now()
	// When every leg is held, the oldest claim is reused, so crowded dials
	// rotate through the candidates instead of all taking the first.
	var oldest twoHopLeg
	var oldestAt time.Time
	for _, leg := range legs {
		if len(leg.Forward) == 0 {
			continue
		}
		if eligible != nil && !eligible(leg) {
			continue
		}
		id := leg.Forward[0].TpID
		if at, held := s.claims[id]; held && now.Sub(at) <= ttl {
			if len(oldest.Forward) == 0 || at.Before(oldestAt) {
				oldest, oldestAt = leg, at
			}
			continue
		}
		s.claims[id] = now
		c.claimed++
		return leg, true
	}
	c.crowded++
	if len(oldest.Forward) > 0 {
		s.claims[oldest.Forward[0].TpID] = now
	}
	return oldest, false
}

// release drops a claim early — a dial that failed before using its path hands
// the intermediate straight back instead of holding it for the full TTL.
func (c *oraclePlanCache) release(src, dst cipher.PubKey, leg twoHopLeg) {
	if c == nil || len(leg.Forward) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.sets[batchKey{src: src, dst: dst}]; s != nil {
		delete(s.claims, leg.Forward[0].TpID)
	}
}

// oraclePlanStats is a point-in-time snapshot for observability.
type oraclePlanStats struct {
	Exits   int    `json:"exits"`
	Legs    int    `json:"legs"`
	Queries uint64 `json:"queries"`
	Shared  uint64 `json:"shared"`
	Hits    uint64 `json:"hits"`
	Claimed uint64 `json:"claimed"`
	Crowded uint64 `json:"crowded"`
}

func (c *oraclePlanCache) stats() oraclePlanStats {
	if c == nil {
		return oraclePlanStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := oraclePlanStats{
		Queries: c.queries,
		Shared:  c.shared,
		Hits:    c.hits,
		Claimed: c.claimed,
		Crowded: c.crowded,
		Exits:   len(c.sets),
	}
	for _, set := range c.sets {
		s.Legs += len(set.legs)
	}
	return s
}

// routeBound is how many one-intermediate routes to dst share no first hop,
// from the last candidate set fetched for it; 0 when none has been fetched.
func (c *oraclePlanCache) routeBound(dst cipher.PubKey) int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.fullBound[dst]; ok {
		return n
	}
	return c.firstHops[dst]
}

// noteRouteBound records dst's route count before dial exclusions, so the pool is not sized
// too small.
func (c *oraclePlanCache) noteRouteBound(dst cipher.PubKey, n int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.fullBound[dst] = n
	c.mu.Unlock()
}

// distinctFirstHops counts the first-hop transports among legs.
func distinctFirstHops(legs []twoHopLeg) int {
	seen := make(map[uuid.UUID]struct{}, len(legs))
	for _, l := range legs {
		if len(l.Forward) > 0 {
			seen[l.Forward[0].TpID] = struct{}{}
		}
	}
	return len(seen)
}

// refreshDue reports whether dst's count is older than every, and if so marks
// a refresh as started so concurrent readers do not start another.
func (c *oraclePlanCache) refreshDue(dst cipher.PubKey, every time.Duration) bool {
	if c == nil || every <= 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	at, counted := c.countedAt[dst]
	if !counted || c.now().Sub(at) < every {
		return false
	}
	c.countedAt[dst] = c.now()
	return true
}

// refreshRouteBound recounts in the background after pool.bound_refresh, since a settled
// pool never dials. A higher count re-arms the fill.
func (r *router) refreshRouteBound(dst cipher.PubKey) {
	oracle := r.dstTransportOracle()
	if oracle == nil || r.tm == nil || !r.oraclePlans.refreshDue(dst, PoolBoundRefresh()) {
		return
	}
	src := r.conf.PubKey
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*oracleQueryTimeout)
		defer cancel()
		if _, err := r.oraclePlans.legsFor(ctx, src, dst, func(fctx context.Context) ([]twoHopLeg, error) {
			return r.fetchOraclePlan(fctx, oracle, src, dst, nil)
		}); err != nil {
			r.logger.WithError(err).Debugf("Route count refresh for %s failed; keeping the last count.", dst)
		}
	}()
}

// disjointRouteBound is the disjoint one-intermediate and direct routes to dst, or 0 (not
// yet known) until the oracle was asked.
func (r *router) disjointRouteBound(dst cipher.PubKey) int {
	n := r.oraclePlans.routeBound(dst)
	if n == 0 || r.tm == nil {
		return n
	}
	r.refreshRouteBound(dst)
	self := r.conf.PubKey
	r.tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp != nil && !tp.Closed() && tp.Entry.Label != transport.LabelSetup && tp.Entry.RemoteEdge(self) == dst {
			n++
		}
		return true
	})
	return n
}

// applyRouteBounds stamps DisjointRoutes on every snapshot, counting each far
// end once however many of its groups are in the set.
func (r *router) applyRouteBounds(infos []MuxInfo) {
	bounds := make(map[cipher.PubKey]int)
	for i := range infos {
		far := infos[i].FarEndPK
		if far.Null() {
			continue
		}
		n, ok := bounds[far]
		if !ok {
			n = r.disjointRouteBound(far)
			bounds[far] = n
		}
		infos[i].DisjointRoutes = n
	}
}
