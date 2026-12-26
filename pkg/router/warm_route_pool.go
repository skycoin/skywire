// A visor-level cache of disjoint route plans (paths only, no route IDs) per exit. A plan
// is only a hint and a miss means a fresh fetch (shared-warm-route-pool.md).

// Package router pkg/router/warm_route_pool.go c2-net-routing
package router

import (
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// defaultWarmPlanTTL bounds cached plan staleness. It covers a burst of tunnel planning and
// stays well under the 5m TPD snapshot TTL.
const defaultWarmPlanTTL = 30 * time.Second

// warmPlanBucketCap bounds the disjoint plans held per exit. Several are needed for later
// aux legs, and the cap bounds memory.
const warmPlanBucketCap = 64

// routePlan is a cached, group-independent path to an exit, with forward and reverse hops
// and keys for matching a caller's exclude sets.
type routePlan struct {
	fwd     []routing.Hop
	rev     []routing.Hop
	firstTp uuid.UUID // fwd[0].TpID — the first-hop transport this plan rides
	// remoteTp is rev[0].TpID, the destination's transport for the leg. It is checked against
	// far-end excludes, else a refused plan is served for its whole TTL.
	remoteTp uuid.UUID
	inter    []cipher.PubKey // intermediate visor PKs (for disjointness matching)
	// source labels where the plan came from, empty for the route finder. It is only reported
	// in the dial-decision event and never affects matching.
	source string
}

// planKey identifies plans to one exit at one min-hops class, so a min_hops>=2 dial is
// never served a direct plan.
type planKey struct {
	dst     cipher.PubKey
	minHops uint16
}

type planBucket struct {
	plans  []routePlan
	filled time.Time
}

// warmRoutePool is the visor-level shared plan cache. Concurrent-safe. One
// instance is held by the router and consulted by every group's aux-leg dial.
type warmRoutePool struct {
	mu     sync.Mutex
	ttl    time.Duration
	now    func() time.Time
	byExit map[planKey]*planBucket

	// metrics (read via stats() for observability; never gate behavior)
	hits   uint64
	misses uint64
	stored uint64
}

// newWarmRoutePool builds the pool. ttl <= 0 follows the live WarmPlanTTL setting, and a
// positive ttl pins it, as tests do.
func newWarmRoutePool(ttl time.Duration) *warmRoutePool {
	if ttl < 0 {
		ttl = 0
	}
	return &warmRoutePool{
		ttl:    ttl,
		now:    time.Now,
		byExit: make(map[planKey]*planBucket),
	}
}

// planTTL is the staleness bound in force for this pool: its pinned value, or
// the live knob when it was built without one.
func (p *warmRoutePool) planTTL() time.Duration {
	if p.ttl > 0 {
		return p.ttl
	}
	return WarmPlanTTL()
}

// planIntermediates returns the intermediate PKs of a forward hop sequence.
func planIntermediates(fwd []routing.Hop) []cipher.PubKey {
	if len(fwd) <= 1 {
		return nil
	}
	src := fwd[0].From
	dst := fwd[len(fwd)-1].To
	out := make([]cipher.PubKey, 0, len(fwd)-1)
	for i := 0; i < len(fwd)-1; i++ {
		pk := fwd[i].To
		if pk == src || pk == dst {
			continue
		}
		out = append(out, pk)
	}
	return out
}

// put records a plan for (dst, minHops) after a successful fetch, deduped by first-hop
// transport. Empty forward plans are ignored.
func (p *warmRoutePool) put(dst cipher.PubKey, minHops uint16, fwd, rev []routing.Hop) {
	p.putSourced(dst, minHops, fwd, rev, "")
}

// putSourced is put with a source label that bestPlanSourced returns. pool_legs.go uses it
// to seed standby tunnel routes.
func (p *warmRoutePool) putSourced(dst cipher.PubKey, minHops uint16, fwd, rev []routing.Hop, source string) {
	if p == nil || len(fwd) == 0 {
		return
	}
	key := planKey{dst: dst, minHops: minHops}
	plan := routePlan{
		fwd:     append([]routing.Hop(nil), fwd...),
		rev:     append([]routing.Hop(nil), rev...),
		firstTp: fwd[0].TpID,
		inter:   planIntermediates(fwd),
		source:  source,
	}
	if len(rev) > 0 {
		plan.remoteTp = rev[0].TpID
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.byExit[key]
	now := p.now()
	if b == nil || now.Sub(b.filled) > p.planTTL() {
		for k, old := range p.byExit {
			if now.Sub(old.filled) > p.planTTL() {
				delete(p.byExit, k)
			}
		}
		// Start a fresh bucket for a new or expired exit, so stale plans cannot outlive their TTL.
		b = &planBucket{plans: make([]routePlan, 0, 4)}
		p.byExit[key] = b
	}
	for i := range b.plans {
		if b.plans[i].firstTp == plan.firstTp {
			b.plans[i] = plan // refresh in place
			b.filled = now
			return
		}
	}
	if len(b.plans) >= WarmPlanBucketCap() {
		b.plans = b.plans[1:] // drop oldest, bounded memory
	}
	b.plans = append(b.plans, plan)
	b.filled = now
	p.stored++
}

// disjointFrom reports whether the plan's first-hop transport and intermediates avoid the
// caller's exclude sets.
func (pl *routePlan) disjointFrom(excludeTps, excludeRemoteTps map[uuid.UUID]struct{}, excludePKs map[cipher.PubKey]struct{}) bool {
	if _, bad := excludeTps[pl.firstTp]; bad {
		return false
	}
	if pl.remoteTp != (uuid.UUID{}) {
		if _, bad := excludeRemoteTps[pl.remoteTp]; bad {
			return false
		}
	}
	for _, pk := range pl.inter {
		if _, bad := excludePKs[pk]; bad {
			return false
		}
	}
	return true
}

// bestPlan returns a fresh cached plan disjoint from the excludes, or false. The slices are
// shared, so callers must treat them as read-only.
func (p *warmRoutePool) bestPlan(dst cipher.PubKey, minHops uint16, excludeTps, excludeRemoteTps []uuid.UUID, excludePKs []cipher.PubKey) (fwd, rev []routing.Hop, ok bool) {
	f, r, _, hit := p.bestPlanSourced(dst, minHops, excludeTps, excludeRemoteTps, excludePKs)
	return f, r, hit
}

// bestPlanSourced is bestPlan plus the plan's source label, empty for route-finder plans.
func (p *warmRoutePool) bestPlanSourced(dst cipher.PubKey, minHops uint16, excludeTps, excludeRemoteTps []uuid.UUID, excludePKs []cipher.PubKey) (fwd, rev []routing.Hop, source string, ok bool) {
	if p == nil {
		return nil, nil, "", false
	}
	key := planKey{dst: dst, minHops: minHops}
	exTp := make(map[uuid.UUID]struct{}, len(excludeTps))
	for _, id := range excludeTps {
		exTp[id] = struct{}{}
	}
	exRemoteTp := make(map[uuid.UUID]struct{}, len(excludeRemoteTps))
	for _, id := range excludeRemoteTps {
		exRemoteTp[id] = struct{}{}
	}
	exPK := make(map[cipher.PubKey]struct{}, len(excludePKs))
	for _, pk := range excludePKs {
		exPK[pk] = struct{}{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.byExit[key]
	if b == nil || p.now().Sub(b.filled) > p.planTTL() {
		if b != nil {
			delete(p.byExit, key) // evict expired bucket
		}
		p.misses++
		return nil, nil, "", false
	}
	for i := range b.plans {
		if b.plans[i].disjointFrom(exTp, exRemoteTp, exPK) {
			p.hits++
			return b.plans[i].fwd, b.plans[i].rev, b.plans[i].source, true
		}
	}
	p.misses++
	return nil, nil, "", false
}

// invalidate drops an exit's cached plans when a relevant transport comes or goes.
func (p *warmRoutePool) invalidate(dst cipher.PubKey) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.byExit {
		if k.dst == dst {
			delete(p.byExit, k)
		}
	}
}

// invalidateAll drops every cached plan (e.g. a bulk transport-set change).
func (p *warmRoutePool) invalidateAll() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.byExit = make(map[planKey]*planBucket)
}

// warmPoolStats is a point-in-time snapshot for observability.
type warmPoolStats struct {
	Exits  int
	Plans  int
	Hits   uint64
	Misses uint64
	Stored uint64
}

func (p *warmRoutePool) stats() warmPoolStats {
	if p == nil {
		return warmPoolStats{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := warmPoolStats{Hits: p.hits, Misses: p.misses, Stored: p.stored}
	s.Exits = len(p.byExit)
	for _, b := range p.byExit {
		s.Plans += len(b.plans)
	}
	return s
}
