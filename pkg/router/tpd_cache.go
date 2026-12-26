// pkg/router/tpd_cache.go — a small TTL cache holding ONE snapshot of
// the whole transport-discovery dataset (the result of a single
// GetAllTransports call), shared by the router's route-calculation
// paths.
//
// Motivation: route calculation is a local operation over the
// transport graph, so the visor needs the transport set in hand
// anyway. calculateLocalRoutes already fetches it in one bulk
// GetAllTransports call; buildHopLookups (the latency-rank + DMSG
// filter for the route-finder path) previously re-derived the same
// data with one GetTransportByID HTTP call *per hop ID*. On a
// multiplexed multi-hop dial that's 12+ IDs × retries — easily past
// TPD's 30-req/min rate limit, so every per-hop lookup returns
// "429 Too Many Requests", buildHopLookups silently degrades to empty
// latency/type, and the route group never assembles.
//
// The fix is structural, not a per-ID band-aid: fetch the whole set
// ONCE, cache it with a short TTL, and serve every hop lookup from the
// in-memory snapshot. TPD entries only change on transport
// register/deregister, so a snapshot is fresh enough for routing
// decisions for minutes; 5m is a comfortable middle that keeps a
// genuinely-removed transport from lingering long enough to mis-route.
//
// This is purely a local read-side cache — we never write back to TPD.
// On a refresh error the previous snapshot is served stale rather than
// dropping to empty, so a transient TPD blip can't break routing.
//
// Longer term the snapshot source should be the on-demand CXO
// subscriber to TPD (the transport manager already mirrors
// register/deregister into a CXO publisher tree) rather than an HTTP
// GetAllTransports round-trip — at which point this cache becomes a
// thin adapter over the CXO-backed store.

// Package router pkg/router/tpd_cache.go c2-net-routing
package router

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// defaultTPDSnapshotTTL is how long a GetAllTransports snapshot is
// served before a refresh. TPD entries are republished on transport
// state change, so minutes-scale staleness is acceptable for routing.
const defaultTPDSnapshotTTL = 5 * time.Minute

// tpdSnapshotCache caches one whole-dataset GetAllTransports result.
// Concurrent-safe: readers take the RLock to grab the current
// immutable snapshot; a refresh builds a NEW snapshot and swaps the
// pointer under the write lock, so a snapshot handed to a caller is
// never mutated underneath it.
type tpdSnapshotCache struct {
	mu   sync.RWMutex
	snap *tpdSnapshot
	// gen counts snapshot rebuilds. It is the identity consumers memoize
	// against (see localRouteMemo): unlike tpdSnapshot.version it is set on
	// EVERY path, including the TTL fallback where there is no CXO timestamp
	// to key on. Starts at 1 so zero can mean "no snapshot / no cache".
	gen   uint64
	ttl   time.Duration
	clock func() time.Time // injectable for tests
	// refreshing is set while a background rebuild runs.
	refreshing atomic.Bool
	// coldFill is held by the caller that fetches the first snapshot.
	coldFill chan struct{}
}

// tpdSnapshot is one immutable view of the transport-discovery set.
//
// byEdge / latencyByID / typeByID / throughputByID are derived lookups
// materialized ONCE per snapshot refresh. calculateLocalRoutes used to
// rebuild all four from the ~16k-entry set on every call; on a NAT'd
// visor with no direct transport to the destination (e.g. the in-browser
// wasm visor) that early-return is skipped, so every browse dial paid
// four full-dataset map builds + a per-edge sort. Under a route-setup
// retry loop that pegged the single js/wasm thread in mallocgc/GC. These
// are immutable once built, so serving them from the snapshot is
// identical output at a fraction of the allocation.
type tpdSnapshot struct {
	entries []*transport.Entry
	byID    map[uuid.UUID]*transport.Entry
	// byEdge maps a pubkey to the (non-setup) transports touching it,
	// each edge list sorted by type preference (direct types before DMSG).
	byEdge map[cipher.PubKey][]*transport.Entry
	// per-TpID metrics, hydrated by TPD's CXO telemetry aggregator.
	latencyByID    map[uuid.UUID]float64
	typeByID       map[uuid.UUID]string
	throughputByID map[uuid.UUID]float64
	// version is the CXO snapshot timestamp this snapshot was built from
	// (zero when built off the non-CXO TTL path). When set, the cache
	// reuses this snapshot until the pinned CXO subscription pushes a newer
	// Root — event-driven invalidation, no timer.
	version time.Time
	// expires is the wall-clock TTL, set for the non-CXO fallback path
	// (a discovery client with no version signal — tests, bare HTTP). It is
	// not consulted on the CXO path.
	expires time.Time
	// gen is the cache's rebuild counter at the time this snapshot was
	// built — a generation identity that exists on both the CXO and the TTL
	// path, which version does not. Never zero for a real snapshot.
	gen uint64
}

// tpdVersioner is implemented by a discovery client whose GetAllTransports
// snapshot is backed by the visor's event-driven CXO subscription and can
// report when that snapshot last advanced. When the client implements it,
// the cache invalidates on the reported timestamp (CXO's own sync cadence)
// instead of a separate 5-minute wall clock that can drift out of phase
// with it; clients that don't (plain HTTP, tests) keep the TTL.
type tpdVersioner interface {
	AllTransportsSyncedAt() (time.Time, bool)
}

// versionProbe returns dc's CXO-snapshot-timestamp probe, or nil when dc
// can't report one (so the caller falls back to the TTL).
func versionProbe(dc any) func() (time.Time, bool) {
	if v, ok := dc.(tpdVersioner); ok {
		return v.AllTransportsSyncedAt
	}
	return nil
}

// deriveTransportLookups materializes the by-edge and per-TpID metric
// maps used by local route calculation. Setup-labeled transports are
// excluded from byEdge (RSN control-plane only); each edge list is
// sorted by type preference so callers try direct types before DMSG.
func deriveTransportLookups(entries []*transport.Entry) (
	byEdge map[cipher.PubKey][]*transport.Entry,
	latencyByID map[uuid.UUID]float64,
	typeByID map[uuid.UUID]string,
	throughputByID map[uuid.UUID]float64,
) {
	byEdge = make(map[cipher.PubKey][]*transport.Entry)
	latencyByID = make(map[uuid.UUID]float64)
	typeByID = make(map[uuid.UUID]string, len(entries))
	throughputByID = make(map[uuid.UUID]float64)
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		typeByID[entry.ID] = string(entry.Type)
		if entry.Latency > 0 {
			latencyByID[entry.ID] = entry.Latency
		}
		if entry.ThroughputBps > 0 {
			throughputByID[entry.ID] = entry.ThroughputBps
		}
		if entry.Label == transport.LabelSetup {
			continue
		}
		for _, edge := range entry.Edges {
			byEdge[edge] = append(byEdge[edge], entry)
		}
	}
	for edge := range byEdge {
		es := byEdge[edge]
		slices.SortStableFunc(es, func(a, b *transport.Entry) int {
			return cmp.Compare(tptypes.TypePreference(a.Type), tptypes.TypePreference(b.Type))
		})
	}
	return byEdge, latencyByID, typeByID, throughputByID
}

// newTPDSnapshotCache returns an empty cache with the default TTL.
func newTPDSnapshotCache() *tpdSnapshotCache {
	return &tpdSnapshotCache{
		coldFill: make(chan struct{}, 1),
		ttl:      defaultTPDSnapshotTTL,
		clock:    time.Now,
	}
}

// buildSnapshot materializes a snapshot (and its derived lookups) from a
// freshly-fetched entry set, stamping it with the CXO version (zero on the
// TTL path), the next generation counter, and the wall-clock TTL floor.
//
// Callers hold c.mu for writing (gen is bumped here).
func (c *tpdSnapshotCache) buildSnapshot(entries []*transport.Entry, version time.Time) *tpdSnapshot {
	c.gen++
	byID := make(map[uuid.UUID]*transport.Entry, len(entries))
	for _, e := range entries {
		if e != nil {
			byID[e.ID] = e
		}
	}
	byEdge, latencyByID, typeByID, throughputByID := deriveTransportLookups(entries)
	return &tpdSnapshot{
		entries:        entries,
		byID:           byID,
		byEdge:         byEdge,
		latencyByID:    latencyByID,
		typeByID:       typeByID,
		throughputByID: throughputByID,
		version:        version,
		expires:        c.clock().Add(c.ttl),
		gen:            c.gen,
	}
}

// snapshot returns a fresh transport-discovery snapshot, fetching a new
// one via fetchAll only when necessary. On a fetch error the previous
// snapshot is returned stale (with the error) so callers can proceed on
// slightly-old data rather than fail the dial; only when there is no prior
// snapshot at all does it return (nil, err).
//
// When version is non-nil and reports ok, the cache is CXO-driven: it
// serves the cached snapshot as long as the reported timestamp is
// unchanged and refetches exactly when it advances — no wall-clock
// refresh, so route data tracks the visor's CXO sync cadence rather than
// an independent 5-minute clock. When version is nil or reports !ok
// (non-CXO client, or the feed isn't primed yet) it falls back to the TTL.
//
// fetchAll is typically DiscoveryClient.GetAllTransports.
//
// Only a cold cache fetches on the caller's time. A stale snapshot — the
// CXO version moved, or the TTL ran out — is served as it is while ONE
// background refresh rebuilds it: the full set is ~16k entries, which in
// a browser tab took ~19 s to fetch and rebuild, and doing that inside
// whichever dial came next spent that dial's whole budget on data that
// was minutes old either way.
func (c *tpdSnapshotCache) snapshot(
	ctx context.Context,
	fetchAll func(context.Context) ([]*transport.Entry, error),
	version func() (time.Time, bool),
) (*tpdSnapshot, error) {
	// CXO-driven path: a snapshot is current until the source's snapshot
	// timestamp moves — no wall clock involved. The visor pins
	// FeedTPDAllTransports (see Manager.Pin), so its CXO subscription is
	// held continuously and lastSyncAt advances only on a real transport
	// change. (The TTL below still governs the non-CXO fallback, where
	// there is no version signal at all.)
	var ts time.Time
	versioned := false
	if version != nil {
		ts, versioned = version()
	}

	c.mu.RLock()
	cur := c.snap
	c.mu.RUnlock()
	if cur != nil {
		var current bool
		if versioned {
			current = !cur.version.IsZero() && cur.version.Equal(ts)
		} else {
			current = c.clock().Before(cur.expires)
		}
		if !current {
			c.refreshInBackground(fetchAll, ts)
		}
		return cur, nil
	}

	// Cold: nothing to serve, so this caller waits, bounded by its ctx.
	select {
	case c.coldFill <- struct{}{}:
		defer func() { <-c.coldFill }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.RLock()
	cur = c.snap
	c.mu.RUnlock()
	if cur != nil { // another caller filled it while we waited
		return cur, nil
	}
	entries, err := fetchAll(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snap = c.buildSnapshot(entries, ts)
	return c.snap, nil
}

// tpdBackgroundRefreshTimeout bounds one background rebuild.
const tpdBackgroundRefreshTimeout = 2 * time.Minute

// refreshInBackground rebuilds the snapshot off the caller's path; at
// most one runs at a time. A failed refresh keeps the snapshot that is
// being served — a transient TPD failure should not break routing.
func (c *tpdSnapshotCache) refreshInBackground(
	fetchAll func(context.Context) ([]*transport.Entry, error),
	ts time.Time,
) {
	if !c.refreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer c.refreshing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), tpdBackgroundRefreshTimeout)
		defer cancel()
		entries, err := fetchAll(ctx)
		if err != nil {
			return
		}
		c.mu.Lock()
		c.snap = c.buildSnapshot(entries, ts)
		c.mu.Unlock()
	}()
}
