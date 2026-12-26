// Package stats pkg/visor/stats/sink.go c3-vis-core
// Sinks mirror telemetry from bbolt, the source of truth, to e.g. CXO. They must not block.
// The treestore needs <date> as a branch, hence /rollup (skywire-specs §07).
package stats

import (
	"bytes"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/telemetrywire"
)

// SinkOp is one (path, value) of a batched Put. A nil Value deletes the path.
type SinkOp struct {
	Path  string
	Value []byte // nil = delete
}

// Sink is a best-effort mirror called from the sampler. PutBatch MUST take the downstream
// lock once per batch, or ticks serialize against every other writer.
type Sink interface {
	Put(path string, value []byte)
	Delete(path string)
	PutBatch(ops []SinkOp)
}

// noopSink is the default Sink used when none is wired. All
// operations are dropped silently.
type noopSink struct{}

func (noopSink) Put(string, []byte) {}
func (noopSink) Delete(string)      {}
func (noopSink) PutBatch([]SinkOp)  {}

// SetSink replaces the Tracker's mirror sink. Pass nil to detach
// (resets to a no-op sink). Safe to call before or after Run.
func (t *Tracker) SetSink(s Sink) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s == nil {
		t.sink = noopSink{}
		return
	}
	t.sink = s
}

// HydrateSink seeds the sink with live transports' shards only (nil isLive means all). It
// returns their signatures for SeedPublishedShards.
func HydrateSink(store *Store, sink Sink, publishWindowDays int, now time.Time, isLive func(id uuid.UUID) bool) (map[uint8][32]byte, error) {
	if publishWindowDays <= 0 {
		return nil, nil
	}

	// Publish only live shards. Re-broadcasting history grew the Root to about 23k objects and
	// broke TPD's fill.
	records, err := store.AllTransportRecords()
	if err != nil {
		return nil, fmt.Errorf("hydrate transports: %w", err)
	}
	byShard := make(map[uint8][]telemetrywire.Entry, telemetrywire.ShardCount)
	for _, rec := range records {
		if rec.Current == nil || (isLive != nil && !isLive(rec.ID)) {
			continue
		}
		sh := telemetrywire.ShardOf(rec.ID)
		byShard[sh] = append(byShard[sh], snapshotToEntry(rec.ID, rec.Current))
	}
	sigs := make(map[uint8][32]byte, len(byShard))
	for sh, es := range byShard {
		slices.SortFunc(es, func(a, b telemetrywire.Entry) int {
			return bytes.Compare(a.ID[:], b.ID[:])
		})
		sink.Put(telemetrywire.LeafPath(sh), telemetrywire.EncodeShard(sh, es))
		sigs[sh] = shardSig(es)
	}
	return sigs, nil
}

// snapshotToEntry converts to the compact wire Entry, shared so hydrate and sampler match.
func snapshotToEntry(id uuid.UUID, s *LiveSnapshot) telemetrywire.Entry {
	var sampled uint32
	if !s.SampledAt.IsZero() {
		if u := s.SampledAt.Unix(); u > 0 {
			sampled = uint32(u) //nolint:gosec // unix seconds fit uint32 until 2106
		}
	}
	typeCode := telemetrywire.TypeToCode(s.Type)
	if s.SameNetwork && typeCode != telemetrywire.TypeUnknown {
		typeCode |= telemetrywire.TypeFlagSameNetwork
	}
	return telemetrywire.Entry{
		ID:            id,
		SentBytes:     s.SentBytes,
		RecvBytes:     s.RecvBytes,
		ThroughputBps: float32(s.ThroughputBps),
		LatMin:        float32(s.LatencyMinMS),
		LatMax:        float32(s.LatencyMaxMS),
		LatAvg:        float32(s.LatencyAvgMS),
		SampledAtUnix: sampled,
		Type:          typeCode,
	}
}

// Path builders. Centralized so the sink consumers and the publisher
// always agree on the wire shape.

func dailyTransportPath(id, date string) string {
	return "transports/" + id + "/" + date + "/rollup"
}

func transportTimelinePath(id, date string) string {
	return "transports/" + id + "/" + date + "/timeline"
}

func tierBitmapPath(tier, date string) string {
	return "tiers/" + tier + "/" + date
}

func serviceBitmapPath(svc, date string) string {
	return "services/" + svc + "/" + date
}
