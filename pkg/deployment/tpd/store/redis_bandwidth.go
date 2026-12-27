// Package store pkg/deployment/tpd/store/redis_bandwidth.go c3-net-discovery
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
)

// Bandwidth key generators
func (s *redisStore) bandwidthPrevKey(tpID, reporterPKHex string) string {
	return fmt.Sprintf("%s:bw:prev:%s:%s", serviceName, tpID, reporterPKHex)
}

func (s *redisStore) bandwidthDailyKey(tpID string, t time.Time) string {
	return fmt.Sprintf("%s:bw:daily:%s:%s", serviceName, tpID, t.Format("2006-01-02"))
}

// bandwidthHistoryTTL is how long live history stays in redis, older days being in the leaf
// archive. The edge pair must outlive the bandwidth data it identifies.
const bandwidthHistoryTTL = 14 * 24 * time.Hour

// bandwidthPrevTTL keeps last counters across a TPD restart or stalled feed, so the gap comes
// out as one delta. With no snapshot a report credits 0.
const bandwidthPrevTTL = 48 * time.Hour

var bandwidthPrevTTLSeconds = int64(bandwidthPrevTTL / time.Second)

// bandwidthEdgesKey stores a transport's "<edge0hex>,<edge1hex>". Without it an expired
// transport's silent edge becomes the zero PK and cannot be rewarded.
func (s *redisStore) bandwidthEdgesKey(tpID string) string {
	return fmt.Sprintf("%s:bw:edges:%s", serviceName, tpID)
}

// Visor-level bandwidth key generators
func (s *redisStore) visorBandwidthDailyKey(pkHex string, t time.Time) string {
	return fmt.Sprintf("%s:bw:visor:daily:%s:%s", serviceName, pkHex, t.Format("2006-01-02"))
}

func (s *redisStore) visorAllKey() string {
	return fmt.Sprintf("%s:bw:visor:all", serviceName)
}

// UpdateBandwidth adds the delta of a reporter's cumulative counters to the transport and
// visor hashes. Snapshots are per reporter so the two edges do not mix.
func (s *redisStore) UpdateBandwidth(ctx context.Context, transportID string,
	reporterPK cipher.PubKey, currentSent, currentRecv uint64, tpType string) error {

	// Never credit the zero PubKey, which would create null edges and ghost bandwidth in
	// /metrics.
	if reporterPK == (cipher.PubKey{}) {
		return nil
	}

	now := time.Now().UTC()
	reporterHex := reporterPK.Hex()
	date := now.Format(MetricsDateFormat)

	// One atomic round trip for the delta (a counter reset counts from zero), the daily hashes
	// and the network total (see redis_daily_totals.go).
	keys := []string{
		s.bandwidthPrevKey(transportID, reporterHex),
		s.bandwidthDailyKey(transportID, now),
		s.visorAllKey(),
		s.visorBandwidthDailyKey(reporterHex, now),
		s.netDailyKey(date),
		s.netDailySinceKey(),
	}
	moved, err := bandwidthScript.Run(ctx, s.client, keys,
		reporterHex, currentSent, currentRecv, now.Unix(), typeOrUnknown(tpType),
		bandwidthPrevTTLSeconds, historyTTLSeconds, int64((400*24*time.Hour)/time.Second), date, s.bandwidthDailyTTLFor(),
	).Int()
	if err != nil {
		return err
	}
	if moved == 1 {
		if id, perr := uuid.Parse(transportID); perr == nil {
			s.today.markDirty(id)
		}
	}
	return nil
}

// UpdateLatency stores the latest latency in lat:<id>, apart from the registration blob whose
// short TTL would drop it. Both edges see one RTT, so the last writer wins.
func (s *redisStore) UpdateLatency(ctx context.Context, transportID string, minMS, maxMS, avgMS float64, tpType string) error {
	// A non-positive field means a partial snapshot, so reject it all. Old visors also push
	// delayed-pong outliers, so reject RTTs above transport.MaxReasonableRTTMs.
	if minMS <= 0 || maxMS <= 0 || avgMS <= 0 ||
		minMS > transport.MaxReasonableRTTMs ||
		maxMS > transport.MaxReasonableRTTMs ||
		avgMS > transport.MaxReasonableRTTMs {
		return nil
	}

	id, err := uuid.Parse(transportID)
	if err != nil {
		return fmt.Errorf("invalid transport id %q: %w", transportID, err)
	}

	rec := LatencyRecord{
		Min:       int64(minMS * 1000),
		Max:       int64(maxMS * 1000),
		Avg:       int64(avgMS * 1000),
		UpdatedAt: time.Now().UTC().Unix(),
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := s.client.Set(ctx, s.latencyKey(id), string(raw), latencyTTL).Err(); err != nil {
		return err
	}
	s.live.setLatency(id, avgMS, time.Now())
	s.today.markDirty(id)
	date := time.Now().UTC().Format(MetricsDateFormat)
	return latencyScript.Run(ctx, s.client,
		[]string{s.netLatencyKey(date), s.netDailyKey(date)},
		transportID, strconv.FormatFloat(avgMS, 'f', -1, 64), typeOrUnknown(tpType), historyTTLSeconds,
	).Err()
}

// UpdateThroughput stores peak goodput in bytes/sec at tput:<id>. It keeps the max, so an
// idle edge's report cannot lower the other edge's peak.
func (s *redisStore) UpdateThroughput(ctx context.Context, transportID string, reporterPK cipher.PubKey, bps float64) error {
	// Zero/negative is "no observation this window" — don't overwrite a
	// good peak with it, and don't attribute to the zero reporter.
	if bps <= 0 || reporterPK == (cipher.PubKey{}) {
		return nil
	}
	id, err := uuid.Parse(transportID)
	if err != nil {
		return fmt.Errorf("invalid transport id %q: %w", transportID, err)
	}
	if prev, err := s.getThroughputRecord(ctx, id); err == nil && prev != nil && prev.Bps > bps {
		bps = prev.Bps // preserve the running peak
	}
	rec := ThroughputRecord{Bps: bps, UpdatedAt: time.Now().UTC().Unix()}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := s.client.Set(ctx, s.throughputKey(id), string(raw), throughputTTL).Err(); err != nil {
		return err
	}
	s.live.setThroughput(id, bps, time.Now())
	return nil
}

// getThroughputRecord reads the durable peak-goodput snapshot for a
// transport, returning (nil, nil) when no record exists.
func (s *redisStore) getThroughputRecord(ctx context.Context, id uuid.UUID) (*ThroughputRecord, error) {
	raw, err := s.client.Get(ctx, s.throughputKey(id)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec ThroughputRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Errorf("decode ThroughputRecord: %w", err)
	}
	return &rec, nil
}

// getLatencyRecord reads the durable latency snapshot for a transport,
// returning (nil, nil) when no record exists.
func (s *redisStore) getLatencyRecord(ctx context.Context, id uuid.UUID) (*LatencyRecord, error) {
	raw, err := s.client.Get(ctx, s.latencyKey(id)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec LatencyRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, fmt.Errorf("decode LatencyRecord: %w", err)
	}
	return &rec, nil
}

// GetTransportBandwidth retrieves bandwidth aggregations for a transport.
func (s *redisStore) GetTransportBandwidth(ctx context.Context, tpID uuid.UUID,
	period string, limit int) ([]BandwidthAggregation, error) {

	transportID := tpID.String()
	now := time.Now().UTC()
	var results []BandwidthAggregation

	switch period {
	case "daily":
		for i := range limit {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			t := now.AddDate(0, 0, -i)
			if !s.liveBandwidthDay(i) {
				date := t.Format(MetricsDateFormat)
				if row, ok := s.archivedDay(ctx, date)[transportID]; ok {
					results = append(results, BandwidthAggregation{TransportID: transportID, Period: "daily", PeriodKey: date, Bandwidth: edgeDayTotal(row)})
				}
				continue
			}
			key := s.bandwidthDailyKey(transportID, t)
			agg, err := s.getBandwidthFromHash(ctx, key, transportID, "daily", t.Format("2006-01-02"))
			if err == nil {
				results = append(results, agg)
			}
		}
	default:
		return nil, fmt.Errorf("invalid period: %s (only 'daily' is supported)", period)
	}

	return results, nil
}

// GetVisorBandwidth retrieves aggregated bandwidth for all transports of a visor.
func (s *redisStore) GetVisorBandwidth(ctx context.Context, pk cipher.PubKey,
	period string, limit int) ([]BandwidthAggregation, error) {

	if period != "daily" {
		return nil, fmt.Errorf("invalid period: %s (only 'daily' is supported)", period)
	}

	entries, err := s.GetTransportsByEdge(ctx, pk)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()

	// Pipeline all HGetAll calls: entries × days
	type bwLookup struct {
		dateStr string
	}
	var lookups []bwLookup
	var cmds []*redis.StringStringMapCmd

	pipe := s.client.Pipeline()
	for d := range limit {
		t := now.AddDate(0, 0, -d)
		dateStr := t.Format("2006-01-02")
		if !s.liveBandwidthDay(d) {
			continue // from the archive below
		}
		for _, entry := range entries {
			key := s.bandwidthDailyKey(entry.ID.String(), t)
			cmds = append(cmds, pipe.HGetAll(ctx, key))
			lookups = append(lookups, bwLookup{dateStr: dateStr})
		}
	}
	_, _ = pipe.Exec(ctx) //nolint:errcheck

	// Aggregate by date
	aggregatedByPeriod := make(map[string]*BandwidthAggregation)
	for i, cmd := range cmds {
		result, err := cmd.Result()
		if err != nil || len(result) == 0 {
			continue
		}
		bw := transportDailyBandwidth(result)
		if bw == 0 {
			continue
		}
		var updatedAt int64
		if val, ok := result["updated_at"]; ok {
			fmt.Sscanf(val, "%d", &updatedAt) //nolint:errcheck,gosec
		}

		dateStr := lookups[i].dateStr
		if existing, ok := aggregatedByPeriod[dateStr]; ok {
			existing.Bandwidth += bw
			if updatedAt > existing.UpdatedAt {
				existing.UpdatedAt = updatedAt
			}
		} else {
			aggregatedByPeriod[dateStr] = &BandwidthAggregation{
				TransportID: pk.Hex(),
				Period:      period,
				PeriodKey:   dateStr,
				Bandwidth:   bw,
				UpdatedAt:   updatedAt,
			}
		}
	}

	for d := bandwidthDailyLiveDays; s.leafArchive != "" && d < limit; d++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		date := now.AddDate(0, 0, -d).Format(MetricsDateFormat)
		day := s.archivedDay(ctx, date)
		for _, entry := range entries {
			row, ok := day[entry.ID.String()]
			if !ok {
				continue
			}
			agg := aggregatedByPeriod[date]
			if agg == nil {
				agg = &BandwidthAggregation{TransportID: pk.Hex(), Period: period, PeriodKey: date}
				aggregatedByPeriod[date] = agg
			}
			agg.Bandwidth += edgeDayTotal(row)
		}
	}

	var results []BandwidthAggregation
	for _, agg := range aggregatedByPeriod {
		results = append(results, *agg)
	}

	return results, nil
}

// BackupAndCleanOldBandwidth writes day-8 visor bandwidth to .txt files and deletes the keys,
// plus older transport daily keys. It only acts if day-8 keys exist.
func (s *redisStore) BackupAndCleanOldBandwidth(ctx context.Context, backupPath string) error {
	if backupPath == "" {
		return nil
	}

	if err := os.MkdirAll(backupPath, 0o750); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}

	now := time.Now().UTC()
	day8 := now.AddDate(0, 0, -8)
	day8Str := day8.Format("2006-01-02")

	// Get all known visor PKs
	allPKHexes, err := s.client.SMembers(ctx, s.visorAllKey()).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}

	pipe := s.client.Pipeline()
	cmds := make([]*redis.StringStringMapCmd, len(allPKHexes))
	for i, pkHex := range allPKHexes {
		cmds[i] = pipe.HGetAll(ctx, s.visorBandwidthDailyKey(pkHex, day8))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return err
	}

	delPipe := s.client.Pipeline()
	for i, pkHex := range allPKHexes {
		result, err := cmds[i].Result()
		if err != nil || len(result) == 0 {
			continue
		}

		var bw uint64
		if val, ok := result["bandwidth"]; ok {
			if _, err := fmt.Sscanf(val, "%d", &bw); err != nil {
				return fmt.Errorf("failed to parse bandwidth value %q: %w", val, err)
			}
		}
		if bw == 0 {
			// No bandwidth data, just delete the key
			delPipe.Del(ctx, s.visorBandwidthDailyKey(pkHex, day8))
			continue
		}

		// Append to per-visor .txt file
		filePath := filepath.Join(backupPath, pkHex+".txt")
		if had, err := os.ReadFile(filePath); err == nil && strings.Contains("\n"+string(had), "\n"+day8Str+" ") { //nolint:gosec
			delPipe.Del(ctx, s.visorBandwidthDailyKey(pkHex, day8))
			continue
		}
		f, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec
		if err != nil {
			s.log.WithError(err).WithField("pk", pkHex).Warn("Failed to open backup file")
			continue
		}
		_, writeErr := fmt.Fprintf(f, "%s %d\n", day8Str, bw)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			s.log.WithField("pk", pkHex).Warn("Failed to write/close backup file")
			continue
		}

		// Delete the Redis key
		delPipe.Del(ctx, s.visorBandwidthDailyKey(pkHex, day8))
	}

	if _, err := delPipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return err
	}

	if err := s.cleanOldBandwidthDaily(ctx, now); err != nil {
		return err
	}

	return s.archiveLeaves(ctx, now)
}
