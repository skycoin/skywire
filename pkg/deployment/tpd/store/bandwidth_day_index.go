// Package store pkg/deployment/tpd/store/bandwidth_day_index.go c3-net-discovery
package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// bwIndexMaxDays is the deepest day the index tracks: the 35-day TTL of the
// bw:daily hashes, so nothing older can exist.
const bwIndexMaxDays = 35

// bwDayIndex records per transport which UTC days in the window have a bw:daily hash, and its
// edge pair. It comes from one SCAN, so metrics reads need not ask redis key by key.
type bwDayIndex struct {
	// anchor is the UTC epoch day the scan ran on. Bit k of a transport's
	// mask means a hash exists for day anchor-k.
	anchor int64
	byID   map[uuid.UUID]uint64
	edges  map[uuid.UUID][2]cipher.PubKey
	// types is each transport's type, where one was found.
	types     map[uuid.UUID]string
	scannedAt time.Time
}

func epochDay(t time.Time) int64 { return t.UTC().Unix() / 86400 }

// dayBit maps a calendar day to its bit in the masks. It returns false for a day after the
// scan, about which nothing is known, or before the window.
func (ix *bwDayIndex) dayBit(t time.Time) (uint, bool) {
	k := ix.anchor - epochDay(t)
	if k < 0 || k >= 64 {
		return 0, false
	}
	return uint(k), true
}

// mayHave reports whether id may have a bw:daily hash on day now-offset. Today and yesterday
// are always true since they may be newer than the scan, and so is a nil index.
func (ix *bwDayIndex) mayHave(id uuid.UUID, day time.Time, offset int) bool {
	if ix == nil || offset <= 1 {
		return true
	}
	k, ok := ix.dayBit(day)
	return ok && ix.byID[id]&(1<<k) != 0
}

// fetchDays returns the day offsets d in [0,days) worth an HGETALL for id
// (see mayHave).
func (ix *bwDayIndex) fetchDays(id uuid.UUID, now time.Time, days int) []int {
	out := make([]int, 0, 4)
	for d := range days {
		if ix.mayHave(id, now.AddDate(0, 0, -d), d) {
			out = append(out, d)
		}
	}
	return out
}

// windowMask is the bit set covering days now-0 .. now-(days-1).
func (ix *bwDayIndex) windowMask(now time.Time, days int) uint64 {
	var m uint64
	for d := range days {
		if k, ok := ix.dayBit(now.AddDate(0, 0, -d)); ok {
			m |= 1 << k
		}
	}
	return m
}

// parseBWDailyKey splits "<prefix><id>:<date>" into its transport id and day.
func parseBWDailyKey(key, prefix string) (uuid.UUID, time.Time, bool) {
	rest := strings.TrimPrefix(key, prefix)
	i := strings.LastIndexByte(rest, ':')
	if i < 0 {
		return uuid.UUID{}, time.Time{}, false
	}
	id, err := uuid.Parse(rest[:i])
	if err != nil {
		return uuid.UUID{}, time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", rest[i+1:])
	if err != nil {
		return uuid.UUID{}, time.Time{}, false
	}
	return id, t, true
}

// edgesFromDailyHash rebuilds the edge keys from "<edgePK>:sent" and ":recv" fields. A lone
// reporter leaves the second key zero, and a legacy combined-only hash returns false.
func edgesFromDailyHash(h map[string]string) ([2]cipher.PubKey, bool) {
	var edges [2]cipher.PubKey
	// A reporter may have fields in both forms; order by hex as before.
	seen := make(map[cipher.PubKey]bool)
	var hexes []string
	for field := range h {
		pk, suffix, ok := reporterFieldSplit(field)
		if !ok || (suffix != "sent" && suffix != "recv") || seen[pk] {
			continue
		}
		seen[pk] = true
		hexes = append(hexes, pk.Hex())
	}
	if len(hexes) == 0 {
		return edges, false
	}
	slices.Sort(hexes)
	n := 0
	for _, hex := range hexes {
		if n >= 2 {
			break
		}
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(hex)); err != nil {
			continue
		}
		edges[n] = pk
		n++
	}
	return edges, n > 0
}

// bwIndexScanTimeout bounds one scan, which no longer stops when the request
// that started it is canceled.
const bwIndexScanTimeout = 5 * time.Minute

// bandwidthIndex returns the cached index, rebuilding it after bwIndexTTL. The scan ignores
// cancellation because readers share it, and only a complete index is cached or returned.
func (s *redisStore) bandwidthIndex(ctx context.Context) (*bwDayIndex, error) {
	if ix, ok := s.bwIndex.get(); ok {
		return ix, nil
	}
	scanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bwIndexScanTimeout)
	defer cancel()
	ix, err := s.scanBandwidthIndex(scanCtx)
	if err != nil {
		return nil, err
	}
	s.bwIndex.put(ix)
	return ix, nil
}

// scanBatch bounds one pipeline in the edge-recovery pass.
const scanBatch = 1000

// scanBandwidthIndex walks bw:daily:* once and recovers each edge pair
// from bw:edges:<id>, or else from the field names of a daily hash.
func (s *redisStore) scanBandwidthIndex(ctx context.Context) (*bwDayIndex, error) {
	started := time.Now()
	now := started.UTC()
	ix := &bwDayIndex{
		anchor:    epochDay(now),
		byID:      make(map[uuid.UUID]uint64),
		edges:     make(map[uuid.UUID][2]cipher.PubKey),
		types:     make(map[uuid.UUID]string),
		scannedAt: started,
	}
	prefix := serviceName + ":bw:daily:"
	iter := s.client.Scan(ctx, 0, prefix+"*", 10000).Iterator()
	for iter.Next(ctx) {
		id, day, ok := parseBWDailyKey(iter.Val(), prefix)
		if !ok {
			continue
		}
		if k, ok := ix.dayBit(day); ok {
			ix.byID[id] |= 1 << k
		}
	}
	if err := iter.Err(); err != nil {
		s.log.WithError(err).Warn("bandwidth index scan failed")
		return nil, fmt.Errorf("bandwidth index scan: %w", err)
	}

	ids := make([]uuid.UUID, 0, len(ix.byID))
	for id := range ix.byID {
		ids = append(ids, id)
	}
	var fallback []uuid.UUID
	for start := 0; start < len(ids); start += scanBatch {
		end := min(start+scanBatch, len(ids))
		batch := ids[start:end]
		pipe := s.client.Pipeline()
		cmds := make([]*redis.StringCmd, len(batch))
		for i, id := range batch {
			cmds[i] = pipe.Get(ctx, s.bandwidthEdgesKey(id.String()))
		}
		_, _ = pipe.Exec(ctx) //nolint:errcheck // per-command results below
		for i, id := range batch {
			if pair, err := cmds[i].Result(); err == nil {
				if e, typ, ok := parseBandwidthEdgePair(pair); ok {
					ix.edges[id] = e
					if typ != "" {
						ix.types[id] = typ
					}
					continue
				}
			}
			fallback = append(fallback, id)
		}
	}
	// Legacy transports without a persisted pair: read the newest daily hash
	// the scan saw for each, pipelined the same way.
	for start := 0; start < len(fallback); start += scanBatch {
		end := min(start+scanBatch, len(fallback))
		batch := fallback[start:end]
		pipe := s.client.Pipeline()
		cmds := make([]*redis.StringStringMapCmd, len(batch))
		for i, id := range batch {
			day := now.AddDate(0, 0, -newestBit(ix.byID[id]))
			cmds[i] = pipe.HGetAll(ctx, s.bandwidthDailyKey(id.String(), day))
		}
		_, _ = pipe.Exec(ctx) //nolint:errcheck // per-command results below
		for i, id := range batch {
			if h, err := cmds[i].Result(); err == nil {
				if e, ok := edgesFromDailyHash(h); ok {
					ix.edges[id] = e
				}
			}
		}
	}
	s.recoverBandwidthTypes(ctx, ix, now)
	s.log.WithField("transports", len(ix.byID)).WithField("edges", len(ix.edges)).
		WithField("took", time.Since(started).Round(time.Millisecond)).
		Debug("Rebuilt bandwidth day index")
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("bandwidth index edges: %w", err)
	}
	return ix, nil
}

// recoverBandwidthTypes fills missing types from the transport ID or its newest uptime hash.
// That hash lives 36 hours, so older transports stay without a type.
func (s *redisStore) recoverBandwidthTypes(ctx context.Context, ix *bwDayIndex, now time.Time) {
	var missing []uuid.UUID
	for id, e := range ix.edges {
		if ix.types[id] != "" {
			continue
		}
		if t := transport.TypeFromTransportID(id, e[0], e[1]); t != "" {
			ix.types[id] = string(t)
			continue
		}
		missing = append(missing, id)
	}
	for start := 0; start < len(missing); start += scanBatch {
		batch := missing[start:min(start+scanBatch, len(missing))]
		pipe := s.client.Pipeline()
		cmds := make([]*redis.StringCmd, len(batch))
		for i, id := range batch {
			day := now.AddDate(0, 0, -newestBit(ix.byID[id])).Format(MetricsDateFormat)
			cmds[i] = pipe.HGet(ctx, tpUptimeKey(id.String(), day), "type")
		}
		_, _ = pipe.Exec(ctx) //nolint:errcheck // a missing hash leaves the type unknown
		for i, id := range batch {
			if typ, err := cmds[i].Result(); err == nil && typ != "" {
				ix.types[id] = internType(typ)
			}
		}
	}
}

// newestBit is the lowest set bit's position: the most recent day with data.
func newestBit(mask uint64) int {
	for k := range 64 {
		if mask&(1<<k) != 0 {
			return k
		}
	}
	return 0
}

// expiredTransportEntries builds entries for unregistered transports with bandwidth in the
// last days, so it still counts. registered is applied fresh, not cached with the index.
func (s *redisStore) expiredTransportEntries(ctx context.Context, registered map[uuid.UUID]bool, days int) ([]*transport.Entry, map[uuid.UUID]bool, error) {
	if days <= 0 || days > bwIndexMaxDays {
		days = bwIndexMaxDays
	}
	ix, err := s.bandwidthIndex(ctx)
	if err != nil {
		return nil, nil, err
	}
	mask := ix.windowMask(time.Now().UTC(), days)
	expiredIDs := make(map[uuid.UUID]bool)
	var entries []*transport.Entry
	for id, bits := range ix.byID {
		if bits&mask == 0 || registered[id] {
			continue
		}
		edges, ok := ix.edges[id]
		if !ok {
			continue // only legacy/combined data, no per-edge fields — skip
		}
		entries = append(entries, &transport.Entry{ID: id, Edges: edges, Type: types.Type(ix.types[id])})
		expiredIDs[id] = true
	}
	if len(entries) == 0 {
		return nil, nil, nil
	}
	return entries, expiredIDs, nil
}
