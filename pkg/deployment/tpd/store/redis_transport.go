// Package store pkg/deployment/tpd/store/redis_transport.go c3-net-discovery
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

func (s *redisStore) RegisterTransport(ctx context.Context, _ cipher.PubKey, sEntry *transport.SignedEntry) error {
	entry := sEntry.Entry
	if entry == nil {
		return ErrBadEntry
	}

	sEntry.Registered = time.Now().UnixNano()
	now := time.Now()

	data := TransportData{
		ID:         entry.ID.String(),
		EdgeA:      entry.Edges[0].Hex(),
		EdgeB:      entry.Edges[1].Hex(),
		Type:       string(entry.Type),
		Label:      string(entry.Label),
		LastUpdate: now.Unix(),
	}

	// Old visors still send SignedEntry.Latency and Bandwidth, but TPD ignores them. Telemetry
	// comes from the visors' CXO feeds (pkg/deployment/tpd/cxoaggregator).

	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}

	tpKey := s.transportKey(entry.ID)
	edgeAKey := s.edgeKey(entry.Edges[0])
	edgeBKey := s.edgeKey(entry.Edges[1])

	// Refresh both edges' index, or one cannot be a route source and multi-hop setup fails. Ghost
	// transports are handled by half-open detection and the entry TTL.
	pipe := s.client.Pipeline()
	pipe.Set(ctx, tpKey, string(raw), s.ttl)
	pipe.SAdd(ctx, s.allTpsIndexKey(), entry.ID.String())
	pipe.SAdd(ctx, edgeAKey, entry.ID.String())
	if s.ttl > 0 {
		pipe.Expire(ctx, edgeAKey, s.ttl)
	}
	if entry.Edges[0] != entry.Edges[1] {
		pipe.SAdd(ctx, edgeBKey, entry.ID.String())
		if s.ttl > 0 {
			pipe.Expire(ctx, edgeBKey, s.ttl)
		}
	}

	// Track visor PKs so they appear in /visors even after transports expire.
	pipe.SAdd(ctx, s.visorAllKey(), entry.Edges[0].Hex())
	if entry.Edges[0] != entry.Edges[1] {
		pipe.SAdd(ctx, s.visorAllKey(), entry.Edges[1].Hex())
	}
	pipe.Expire(ctx, s.visorAllKey(), 400*24*time.Hour)

	// Store the edge pair as long as the bandwidth it names, so an expired transport's silent
	// edge is not lost to the zero PK.
	if entry.Edges[0] != (cipher.PubKey{}) && entry.Edges[1] != (cipher.PubKey{}) {
		pipe.Set(ctx, s.bandwidthEdgesKey(entry.ID.String()),
			bandwidthEdgesValue(entry), s.bandwidthEdgesTTL())
	}

	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}

	// Invalidate the per-edge entry cache so mirrorEdges (called by the
	// API layer right after this returns) re-fetches the post-write list.
	s.edgeCache.Invalidate(entry.Edges[0], entry.Edges[1])
	s.live.put([]*transport.Entry{entry}, now)

	return nil
}

// RegisterTransportsBatch registers many transports in one redis pipeline to cut round trips
// and syscalls.
func (s *redisStore) RegisterTransportsBatch(ctx context.Context, _ cipher.PubKey, entries []*transport.SignedEntry) error {
	if len(entries) == 0 {
		return nil
	}

	pipe := s.client.Pipeline()
	now := time.Now()

	for _, sEntry := range entries {
		entry := sEntry.Entry
		if entry == nil {
			continue
		}
		sEntry.Registered = now.UnixNano()

		data := TransportData{
			ID:         entry.ID.String(),
			EdgeA:      entry.Edges[0].Hex(),
			EdgeB:      entry.Edges[1].Hex(),
			Type:       string(entry.Type),
			Label:      string(entry.Label),
			LastUpdate: now.Unix(),
		}
		// bw/latency from SignedEntry no longer persisted — see
		// RegisterTransport above.

		raw, err := json.Marshal(data)
		if err != nil {
			continue
		}

		tpKey := s.transportKey(entry.ID)
		edgeAKey := s.edgeKey(entry.Edges[0])

		// Refresh BOTH edges' per-edge index (see RegisterTransport).
		pipe.Set(ctx, tpKey, string(raw), s.ttl)
		pipe.SAdd(ctx, s.allTpsIndexKey(), entry.ID.String())
		pipe.SAdd(ctx, edgeAKey, entry.ID.String())
		if s.ttl > 0 {
			pipe.Expire(ctx, edgeAKey, s.ttl)
		}
		if entry.Edges[0] != entry.Edges[1] {
			edgeBKey := s.edgeKey(entry.Edges[1])
			pipe.SAdd(ctx, edgeBKey, entry.ID.String())
			if s.ttl > 0 {
				pipe.Expire(ctx, edgeBKey, s.ttl)
			}
		}
		pipe.SAdd(ctx, s.visorAllKey(), entry.Edges[0].Hex())
		if entry.Edges[0] != entry.Edges[1] {
			pipe.SAdd(ctx, s.visorAllKey(), entry.Edges[1].Hex())
		}

		// Persist the real edge pair so recoverBandwidthEdges keeps
		// the counterparty identifiable after expiry — see RegisterTransport.
		if entry.Edges[0] != (cipher.PubKey{}) && entry.Edges[1] != (cipher.PubKey{}) {
			pipe.Set(ctx, s.bandwidthEdgesKey(entry.ID.String()),
				bandwidthEdgesValue(entry), s.bandwidthEdgesTTL())
		}
	}

	pipe.Expire(ctx, s.visorAllKey(), 400*24*time.Hour)

	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}

	// Invalidate every touched edge so mirrorEdges sees the post-batch
	// state on the next GetTransportsByEdge call.
	for _, sEntry := range entries {
		if sEntry == nil || sEntry.Entry == nil {
			continue
		}
		s.edgeCache.Invalidate(sEntry.Entry.Edges[0], sEntry.Entry.Edges[1])
	}
	live := make([]*transport.Entry, 0, len(entries))
	for _, sEntry := range entries {
		if sEntry != nil && sEntry.Entry != nil {
			live = append(live, sEntry.Entry)
		}
	}
	s.live.put(live, now)
	return nil
}

func (s *redisStore) DeregisterTransport(ctx context.Context, id uuid.UUID) error {
	// First get the transport to know the edges
	entry, err := s.GetTransportByID(ctx, id)
	if err != nil {
		if errors.Is(err, ErrTransportNotFound) {
			return nil // Already deleted
		}
		return err
	}

	tpKey := s.transportKey(id)
	edgeAKey := s.edgeKey(entry.Edges[0])
	edgeBKey := s.edgeKey(entry.Edges[1])

	pipe := s.client.Pipeline()
	pipe.Del(ctx, tpKey)
	pipe.SRem(ctx, edgeAKey, id.String())
	pipe.SRem(ctx, s.allTpsIndexKey(), id.String())
	if entry.Edges[0] != entry.Edges[1] {
		pipe.SRem(ctx, edgeBKey, id.String())
	}

	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	s.live.del(id)

	s.edgeCache.Invalidate(entry.Edges[0], entry.Edges[1])
	return nil
}

func (s *redisStore) GetTransportByID(ctx context.Context, id uuid.UUID) (*transport.Entry, error) {
	tpKey := s.transportKey(id)

	raw, err := s.client.Get(ctx, tpKey).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrTransportNotFound
		}
		return nil, err
	}

	var data TransportData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, err
	}

	entry, err := s.dataToEntry(data)
	if err != nil {
		return nil, err
	}
	rec, _ := s.getLatencyRecord(ctx, id) //nolint:errcheck // best-effort overlay; entry stays usable without latency
	if rec != nil && rec.Avg > 0 {
		entry.Latency = float64(rec.Avg) / 1000.0
	}
	trec, _ := s.getThroughputRecord(ctx, id) //nolint:errcheck // best-effort overlay; entry stays usable without throughput
	if trec != nil && trec.Bps > 0 {
		entry.ThroughputBps = trec.Bps
	}
	return entry, nil
}

// GetTransportsByEdge returns pk's transports with durable latency. Callers that do not need
// latency should use GetTransportsByEdgeNoLatency, which is cheaper.
func (s *redisStore) GetTransportsByEdge(ctx context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	if entries, ok := s.liveByEdge(pk, true); ok {
		return entries, s.edgeErr(entries)
	}
	entries, err := s.getTransportsByEdge(ctx, pk)
	if err != nil {
		return nil, err
	}
	s.hydrateDurableLatency(ctx, entries)
	s.edgeCache.Put(pk, entries)
	return entries, nil
}

// GetTransportsByEdgeNoLatency skips the overlay, so Latency is what the tp:<id> blob holds,
// typically 0 (#2418).
func (s *redisStore) GetTransportsByEdgeNoLatency(ctx context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	if entries, ok := s.edgeCache.Get(pk); ok {
		return entries, nil
	}
	return s.getTransportsByEdge(ctx, pk)
}

// getTransportsByEdge does the MGET and decode, with no latency or cache write, for both
// public methods.
func (s *redisStore) getTransportsByEdge(ctx context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	if entries, ok := s.liveByEdge(pk, false); ok {
		return entries, s.edgeErr(entries)
	}
	if entries, ok := s.edgeCache.Get(pk); ok {
		return entries, nil
	}

	edgeKey := s.edgeKey(pk)

	ids, err := s.client.SMembers(ctx, edgeKey).Result()
	if err != nil {
		return nil, err
	}

	if len(ids) == 0 {
		return nil, ErrTransportNotFound
	}

	// Build transport keys and filter out unparseable UUIDs
	type idMapping struct {
		idStr string
		id    uuid.UUID
	}
	mappings := make([]idMapping, 0, len(ids))
	keys := make([]string, 0, len(ids))
	for _, idStr := range ids {
		id, err := uuid.Parse(idStr)
		if err != nil {
			continue
		}
		mappings = append(mappings, idMapping{idStr: idStr, id: id})
		keys = append(keys, s.transportKey(id))
	}

	if len(keys) == 0 {
		return nil, ErrTransportNotFound
	}

	// Fetch all transport values in one MGET call
	vals, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}

	entries := make([]*transport.Entry, 0, len(vals))
	var staleIDs []any
	for i, val := range vals {
		raw, ok := val.(string)
		if !ok || raw == "" {
			// Transport expired or missing, mark for cleanup
			staleIDs = append(staleIDs, mappings[i].idStr)
			continue
		}

		var data TransportData
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			continue
		}

		entry, err := s.dataToEntry(data)
		if err != nil {
			continue
		}
		entries = append(entries, entry)
	}

	// Clean up stale IDs from the edge set via pipeline
	if len(staleIDs) > 0 {
		pipe := s.client.Pipeline()
		pipe.SRem(ctx, edgeKey, staleIDs...)
		_, _ = pipe.Exec(ctx) //nolint:errcheck
	}

	if len(entries) == 0 {
		return nil, ErrTransportNotFound
	}
	return entries, nil
}

func (s *redisStore) GetNumberOfTransports(ctx context.Context) (map[types.Type]int, error) {
	response := map[types.Type]int{
		types.STCP:  0,
		types.STCPR: 0,
		types.SUDPH: 0,
		types.DMSG:  0,
	}

	keys, ids, err := s.allTransportKeysFromIndex(ctx)
	if err != nil {
		return nil, err
	}

	const mgetBatch = 10000
	var stale []any
	for i := 0; i < len(keys); i += mgetBatch {
		end := min(i+mgetBatch, len(keys))
		vals, err := s.client.MGet(ctx, keys[i:end]...).Result()
		if err != nil {
			// A count map cannot mark itself partial, and a short count looks like the network shrinking,
			// so fail instead.
			return nil, fmt.Errorf("transport count is incomplete: batch %d-%d failed: %w", i, end, err)
		}
		for j, val := range vals {
			raw, ok := val.(string)
			if !ok || raw == "" {
				stale = append(stale, ids[i+j])
				continue
			}
			var data TransportData
			if err := json.Unmarshal([]byte(raw), &data); err != nil {
				continue
			}
			response[types.Type(data.Type)]++
		}
	}
	s.maybeReapStaleTransports(stale)

	return response, nil
}

// GetTransportSummary counts totals, types and visors in one index and MGET pass, decoding
// only type and edges, so a cold stats request is cheap.
func (s *redisStore) GetTransportSummary(ctx context.Context, selfTransports bool) (*TransportSummary, error) {
	keys, ids, err := s.allTransportKeysFromIndex(ctx)
	if err != nil {
		return nil, err
	}

	summary := &TransportSummary{ByType: make(map[string]int)}
	uniqueVisors := make(map[string]struct{})

	const mgetBatch = 10000
	var stale []any
	for i := 0; i < len(keys); i += mgetBatch {
		end := min(i+mgetBatch, len(keys))
		vals, err := s.client.MGet(ctx, keys[i:end]...).Result()
		if err != nil {
			// A failed batch drops up to mgetBatch transports. Mark the result partial so the caller does
			// not read it as the network shrinking.
			summary.Partial = true
			summary.MissingBatches++
			continue
		}
		for j, val := range vals {
			raw, ok := val.(string)
			if !ok || raw == "" {
				stale = append(stale, ids[i+j])
				continue
			}
			var data TransportData
			if err := json.Unmarshal([]byte(raw), &data); err != nil {
				continue
			}
			if !selfTransports && data.EdgeA == data.EdgeB {
				continue
			}
			summary.Total++
			summary.ByType[data.Type]++
			if data.EdgeA != "" {
				uniqueVisors[data.EdgeA] = struct{}{}
			}
			if data.EdgeB != "" {
				uniqueVisors[data.EdgeB] = struct{}{}
			}
		}
	}
	s.maybeReapStaleTransports(stale)

	summary.UniqueVisors = len(uniqueVisors)
	return summary, nil
}

func (s *redisStore) GetAllTransports(ctx context.Context, selfTransports bool) ([]*transport.Entry, error) {
	if entries, ok := s.live.snapshot(selfTransports, false, time.Now()); ok {
		return entries, nil
	}
	if entries, ok := s.allTpsCache.Get(selfTransports, false); ok {
		return entries, nil
	}
	entries, err := s.scanAllTransports(ctx, selfTransports, false)
	if err != nil {
		return nil, err
	}
	s.allTpsCache.Put(selfTransports, false, entries)
	return entries, nil
}

// GetAllTransportsWithLatency returns all transports with durable latency, cached like
// GetAllTransports. The route finder type-asserts for it and falls back without it.
func (s *redisStore) GetAllTransportsWithLatency(ctx context.Context, selfTransports bool) ([]*transport.Entry, error) {
	return s.getAllTransportsWithQoS(ctx, selfTransports)
}

func (s *redisStore) getAllTransportsWithQoS(ctx context.Context, selfTransports bool) ([]*transport.Entry, error) {
	if entries, ok := s.live.snapshot(selfTransports, true, time.Now()); ok {
		return entries, nil
	}
	if entries, ok := s.allTpsCache.Get(selfTransports, true); ok {
		return entries, nil
	}
	entries, err := s.scanAllTransports(ctx, selfTransports, true)
	if err != nil {
		return nil, err
	}
	s.hydrateDurableLatency(ctx, entries)
	s.allTpsCache.Put(selfTransports, true, entries)
	return entries, nil
}

// hydrateDurableLatency overlays lat:<id> onto entry.Latency. It is best effort, and on error
// the entry keeps what the scan gave.
func (s *redisStore) hydrateDurableLatency(ctx context.Context, entries []*transport.Entry) {
	if len(entries) == 0 {
		return
	}
	keys := make([]string, len(entries))
	for i, e := range entries {
		keys[i] = s.latencyKey(e.ID)
	}
	vals, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return
	}
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok || raw == "" {
			continue
		}
		var rec LatencyRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			continue
		}
		if rec.Avg > 0 {
			// Same us → ms conversion dataToEntry applies.
			entries[i].Latency = float64(rec.Avg) / 1000.0
		}
	}
	s.hydrateDurableThroughput(ctx, entries)
}

// hydrateDurableThroughput overlays tput:<id> onto ThroughputBps. A missing or unreadable
// record leaves the registered value.
func (s *redisStore) hydrateDurableThroughput(ctx context.Context, entries []*transport.Entry) {
	if len(entries) == 0 {
		return
	}
	keys := make([]string, len(entries))
	for i, e := range entries {
		keys[i] = s.throughputKey(e.ID)
	}
	vals, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return
	}
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok || raw == "" {
			continue
		}
		var rec ThroughputRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			continue
		}
		if rec.Bps > 0 {
			entries[i].ThroughputBps = rec.Bps
		}
	}
}

// scanAllTransports reads the id index set and MGETs the values, removing members whose key
// expired without a deregister.
func (s *redisStore) scanAllTransports(ctx context.Context, selfTransports, withQoS bool) ([]*transport.Entry, error) {
	keys, ids, err := s.allTransportKeysFromIndex(ctx)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, nil
	}

	const mgetBatch = 10000
	var entries []*transport.Entry
	var stale []any

	for i := 0; i < len(keys); i += mgetBatch {
		end := min(i+mgetBatch, len(keys))

		vals, err := s.client.MGet(ctx, keys[i:end]...).Result()
		if err != nil {
			return nil, err
		}

		for j, val := range vals {
			raw, ok := val.(string)
			if !ok || raw == "" {
				stale = append(stale, ids[i+j])
				continue
			}

			var data TransportData
			if err := json.Unmarshal([]byte(raw), &data); err != nil {
				continue
			}

			var entry *transport.Entry
			if withQoS {
				entry, err = s.dataToEntry(data)
			} else {
				entry, err = s.dataToEntryCore(data)
			}
			if err != nil {
				continue
			}

			if !selfTransports && entry.Edges[0] == entry.Edges[1] {
				continue
			}

			entries = append(entries, entry)
		}
	}
	s.maybeReapStaleTransports(stale)

	return entries, nil
}

// allTpsIndexKey is the SET of all live transport IDs, kept on register and deregister. Hot
// key builders concatenate because Sprintf allocates more.
func (s *redisStore) allTpsIndexKey() string {
	return serviceName + ":tp:_index"
}

// allTransportKeysFromIndex returns the keys and ids from the index set, as parallel slices.
// Use ids to SREM members that MGET misses.
func (s *redisStore) allTransportKeysFromIndex(ctx context.Context) (keys, ids []string, err error) {
	ids, err = s.client.SMembers(ctx, s.allTpsIndexKey()).Result()
	if err != nil {
		return nil, nil, err
	}
	keys = make([]string, len(ids))
	for i, id := range ids {
		keys[i] = serviceName + ":tp:" + id
	}
	return keys, ids, nil
}

// maybeReapStaleTransports removes index members whose key expired without a deregister. It
// does not block the read.
func (s *redisStore) maybeReapStaleTransports(stale []any) {
	if len(stale) == 0 {
		return
	}
	go func() {
		s.client.SRem(context.Background(), s.allTpsIndexKey(), stale...) //nolint:errcheck
	}()
}

func (s *redisStore) transportKey(id uuid.UUID) string {
	return serviceName + ":tp:" + id.String()
}

func (s *redisStore) latencyKey(id uuid.UUID) string {
	return serviceName + ":lat:" + id.String()
}

func (s *redisStore) throughputKey(id uuid.UUID) string {
	return serviceName + ":tput:" + id.String()
}

func (s *redisStore) edgeKey(pk cipher.PubKey) string {
	return serviceName + ":edge:" + pk.Hex()
}

// dataToEntry converts TransportData to Entry with full QoS metrics.
// Used for endpoints that require bandwidth/latency data.
func (s *redisStore) dataToEntry(data TransportData) (*transport.Entry, error) {
	entry, err := s.dataToEntryCore(data)
	if err != nil {
		return nil, err
	}
	// Convert latency from microseconds to milliseconds for backwards compatibility
	entry.Latency = float64(data.LatencyAvg) / 1000.0
	entry.Bandwidth = data.Bandwidth
	return entry, nil
}

// dataToEntryCore converts TransportData to Entry without QoS metrics.
// Used for /all-transports which should not include bandwidth/latency per spec.
func (s *redisStore) dataToEntryCore(data TransportData) (*transport.Entry, error) {
	id, err := uuid.Parse(data.ID)
	if err != nil {
		return nil, err
	}

	edgeA, err := s.pkCache.Parse(data.EdgeA)
	if err != nil {
		return nil, err
	}
	edgeB, err := s.pkCache.Parse(data.EdgeB)
	if err != nil {
		return nil, err
	}

	return &transport.Entry{
		ID:    id,
		Edges: [2]cipher.PubKey{edgeA, edgeB},
		Type:  types.Type(data.Type),
		Label: transport.Label(data.Label),
	}, nil
}
