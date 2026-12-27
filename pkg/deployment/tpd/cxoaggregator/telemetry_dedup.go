// Package cxoaggregator pkg/deployment/tpd/cxoaggregator/telemetry_dedup.go c3-net-discovery
//
// An unchanged shard is applied once, though every Root carries it. Its transports still get
// a heartbeat, at most one per heartbeatEvery to not inflate uptime.
package cxoaggregator

import (
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// heartbeatEvery paces a transport's telemetry heartbeats, well under the 5-minute slot so
// none is missed.
const heartbeatEvery = 90 * time.Second

// telemetryStateSweepAfter bounds the memory the dedup state holds: entries
// untouched this long belong to transports or shards that are gone.
const telemetryStateSweepAfter = 30 * time.Minute

type shardKey struct {
	reporter cipher.PubKey
	shard    uint8
}

type shardSeen struct {
	sum [32]byte
	at  time.Time
}

// telemetryState is the dedup state. Its zero value is ready to use.
type telemetryState struct {
	mu        sync.Mutex
	shards    map[shardKey]shardSeen
	beats     map[uuid.UUID]time.Time
	lastSweep time.Time
}

// unchanged reports whether reporter's shard carries the bytes last
// applied in full, refreshing the entry's age if so.
func (t *telemetryState) unchanged(reporter cipher.PubKey, shard uint8, sum [32]byte, now time.Time) bool {
	k := shardKey{reporter, shard}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweepLocked(now)
	prev, ok := t.shards[k]
	if !ok || prev.sum != sum {
		return false
	}
	t.shards[k] = shardSeen{sum: sum, at: now}
	return true
}

// applied records that reporter's shard with these bytes was applied in
// full. Only then: a shard whose apply ran out of time is applied again.
func (t *telemetryState) applied(reporter cipher.PubKey, shard uint8, sum [32]byte, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.shards == nil {
		t.shards = make(map[shardKey]shardSeen)
	}
	t.shards[shardKey{reporter, shard}] = shardSeen{sum: sum, at: now}
}

// beatDue reports whether transport id is due an uptime heartbeat at now,
// and records it if so.
func (t *telemetryState) beatDue(id uuid.UUID, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.beats == nil {
		t.beats = make(map[uuid.UUID]time.Time)
	}
	if last, ok := t.beats[id]; ok && now.Sub(last) < heartbeatEvery {
		return false
	}
	t.beats[id] = now
	return true
}

// sweepLocked drops entries untouched for telemetryStateSweepAfter, at
// most once per that interval. Caller holds t.mu.
func (t *telemetryState) sweepLocked(now time.Time) {
	if now.Sub(t.lastSweep) < telemetryStateSweepAfter {
		return
	}
	t.lastSweep = now
	for k, s := range t.shards {
		if now.Sub(s.at) > telemetryStateSweepAfter {
			delete(t.shards, k)
		}
	}
	for id, at := range t.beats {
		if now.Sub(at) > telemetryStateSweepAfter {
			delete(t.beats, id)
		}
	}
}
