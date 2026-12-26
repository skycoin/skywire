// A TTL cache of one GetAllTransports snapshot, shared by route calculation so per-hop
// lookups do not hit TPD's rate limit. A failed refresh serves the stale snapshot.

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

// defaultTPDSnapshotTTL is how long a snapshot is served before a refresh. Minutes of
// staleness are acceptable for routing.
const defaultTPDSnapshotTTL = 5 * time.Minute

// tpdSnapshotCache caches one GetAllTransports result. A refresh builds a new snapshot and
// swaps the pointer, so a returned snapshot is never mutated.
type tpdSnapshotCache struct {
	mu   sync.RWMutex
	snap *tpdSnapshot
	// gen counts rebuilds and is what consumers memoize against. Unlike version it is set on the
	// TTL path too. It starts at 1, so zero means no snapshot.
	gen   uint64
	ttl   time.Duration
	clock func() time.Time // injectable for tests
	// refreshing is set while a background rebuild runs.
	refreshing atomic.Bool
	// coldFill is held by the caller that fetches the first snapshot.
	coldFill chan struct{}
}

// tpdSnapshot is one immutable view of the transport set, with lookups built once per
// refresh because rebuilding them per dial overloaded the single js/wasm thread.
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
	// version is the CXO timestamp of this snapshot, zero on the TTL path. When set, the
	// snapshot is reused until CXO pushes a newer Root.
	version time.Time
	// expires is the wall-clock TTL for the non-CXO path. The CXO path does not use it.
	expires time.Time
	// gen is the rebuild counter when this snapshot was built. It exists on both paths and is
	// never zero for a real snapshot.
	gen uint64
}

// tpdVersioner is a discovery client backed by the CXO subscription that reports when the
// snapshot advanced. The cache then invalidates on that instead of the TTL.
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

// deriveTransportLookups builds the by-edge and per-TpID metric maps. byEdge excludes setup
// transports (RSN control plane) and is sorted by type preference.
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

// buildSnapshot builds a snapshot and its lookups with the CXO version, next gen and TTL.
// Callers must hold c.mu for writing.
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

// snapshot fetches only on a cold cache. A stale one (CXO moved or TTL ran out) is served
// while one background refresh runs. It returns (nil, err) only with no prior data.
func (c *tpdSnapshotCache) snapshot(
	ctx context.Context,
	fetchAll func(context.Context) ([]*transport.Entry, error),
	version func() (time.Time, bool),
) (*tpdSnapshot, error) {
	// On the CXO path a snapshot is current until the source timestamp moves. The visor pins
	// FeedTPDAllTransports, so it changes only on a real transport change.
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

// refreshInBackground rebuilds off the caller's path, one at a time. A failed refresh keeps
// the served snapshot.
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
