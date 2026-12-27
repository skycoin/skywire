// Package api pkg/deployment/tpd/api/reconcile_throttle.go c3-net-discovery
package api

import (
	"hash/fnv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// reconcileThrottle cuts redis writes from constant CXO republishes. Changed entries are
// written in full, unchanged ones get EXPIRE after refreshGap, heartbeats are paced.

const (
	// defaultReconcileRefreshGap is used until SetEntryTimeout is called.
	// A third of the default 5 min entry TTL.
	defaultReconcileRefreshGap = 100 * time.Second
	// reconcileHeartbeatGap dedupes both edges' reports of a transport before the store, which
	// writes one heartbeat per 5-minute slot (store/transport_beat_memo.go).
	reconcileHeartbeatGap = 30 * time.Second
)

type reconcileMark struct {
	fp           uint64
	registeredAt time.Time
	heartbeatAt  time.Time
	// listedAt is when each edge (by EdgeIndex) last listed the transport
	// in a snapshot; zero once that edge's snapshot omits it.
	listedAt [2]time.Time
}

type reconcileThrottle struct {
	mu           sync.Mutex
	refreshGap   time.Duration
	heartbeatGap time.Duration
	marks        map[uuid.UUID]*reconcileMark
	sweptAt      time.Time
}

func newReconcileThrottle(refreshGap, heartbeatGap time.Duration) *reconcileThrottle {
	return &reconcileThrottle{
		refreshGap:   refreshGap,
		heartbeatGap: heartbeatGap,
		marks:        make(map[uuid.UUID]*reconcileMark),
	}
}

// setRefreshGap adjusts the registration gap (from the configured TTL).
func (t *reconcileThrottle) setRefreshGap(d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refreshGap = d
}

// entryFingerprint covers a transport's edges and type, not the label. The edges label it
// differently, so including it re-registered the transport on every report.
func entryFingerprint(e *transport.Entry) uint64 {
	h := fnv.New64a()
	h.Write(e.Edges[0][:])  //nolint:errcheck,gosec
	h.Write(e.Edges[1][:])  //nolint:errcheck,gosec
	h.Write([]byte(e.Type)) //nolint:errcheck,gosec
	// A local link has one reporter, its host, whose label says whether the
	// service reads the system feed, so a new label must be written.
	if types.Local(e.Type) {
		h.Write([]byte(e.Label)) //nolint:errcheck,gosec
	}
	return h.Sum64()
}

// plan splits entries into those to write, to touch and to heartbeat, marking all done as of
// now. A failed write must be handed back through forget so it is retried.
func (t *reconcileThrottle) plan(now time.Time, entries []*transport.Entry) (register, touch, heartbeat []*transport.Entry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweepLocked(now)
	for _, e := range entries {
		fp := entryFingerprint(e)
		m := t.marks[e.ID]
		if m == nil {
			m = &reconcileMark{}
			t.marks[e.ID] = m
		}
		switch {
		case m.fp != fp || m.registeredAt.IsZero():
			m.fp, m.registeredAt = fp, now
			register = append(register, e)
		case now.Sub(m.registeredAt) >= t.refreshGap:
			m.registeredAt = now
			touch = append(touch, e)
		}
		if now.Sub(m.heartbeatAt) >= t.heartbeatGap {
			m.heartbeatAt = now
			heartbeat = append(heartbeat, e)
		}
	}
	return register, touch, heartbeat
}

// listed records that reporter's snapshot lists entries (after plan, which
// made their marks).
func (t *reconcileThrottle) listed(now time.Time, reporter cipher.PubKey, entries []*transport.Entry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range entries {
		if m, i := t.marks[e.ID], e.EdgeIndex(reporter); m != nil && i >= 0 {
			m.listedAt[i] = now
		}
	}
}

// listedByOther reports whether the other edge listed e within refreshGap, and records that
// reporter no longer does. Lists lag, so a transport is deleted only when neither has it.
func (t *reconcileThrottle) listedByOther(now time.Time, reporter cipher.PubKey, e *transport.Entry) bool {
	i := e.EdgeIndex(reporter)
	if i < 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.marks[e.ID]
	if m == nil {
		return false
	}
	m.listedAt[i] = time.Time{}
	other := m.listedAt[1-i]
	return !other.IsZero() && now.Sub(other) < t.refreshGap
}

// forget clears the registration mark of entries whose write failed.
func (t *reconcileThrottle) forget(entries []*transport.Entry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range entries {
		if m := t.marks[e.ID]; m != nil {
			m.registeredAt = time.Time{}
		}
	}
}

// forgetID clears the mark of a transport deleted outside reconcile, shared by both edges,
// or their next snapshots would only touch an entry that no longer exists.
func (t *reconcileThrottle) forgetID(id uuid.UUID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := t.marks[id]; m != nil {
		m.registeredAt = time.Time{}
	}
}

// sweepLocked drops marks of transports not seen for a few refresh gaps,
// so the map tracks live transports rather than every one ever reported.
func (t *reconcileThrottle) sweepLocked(now time.Time) {
	if now.Sub(t.sweptAt) < t.refreshGap {
		return
	}
	t.sweptAt = now
	stale := 4 * t.refreshGap
	for id, m := range t.marks {
		last := m.registeredAt
		if m.heartbeatAt.After(last) {
			last = m.heartbeatAt
		}
		if now.Sub(last) > stale {
			delete(t.marks, id)
		}
	}
}

// seed marks stored entries as registered one refreshGap ago, so after a restart they are
// touched and the whole mesh is not rewritten.
func (t *reconcileThrottle) seed(now time.Time, entries []*transport.Entry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	at := now.Add(-t.refreshGap)
	for _, e := range entries {
		if e == nil {
			continue
		}
		if _, ok := t.marks[e.ID]; !ok {
			t.marks[e.ID] = &reconcileMark{fp: entryFingerprint(e), registeredAt: at}
		}
	}
}
