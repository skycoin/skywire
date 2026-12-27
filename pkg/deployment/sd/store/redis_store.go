// Package store pkg/deployment/sd/store/redis_store.go c3-net-discovery
package store

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/fastjson"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
)

var json = fastjson.JSON

const (
	serviceKeyPrefix   = "service:"
	serviceTypesSetKey = "service_types"

	// mgetChunkSize bounds how many keys go into a single MGET. Redis is
	// single-threaded, so one MGET over hundreds of keys (e.g. every
	// service:skysocks:<pk>) blocks the server for the whole batch —
	// ~40ms in production — starving every other client's command,
	// including dmsg-discovery's tiny GET entry:<pk>. Issuing the fan-out
	// in bounded batches lets redis interleave other clients between
	// chunks. 256 keeps each MGET well under the starvation threshold
	// while keeping round-trips low.
	mgetChunkSize = 256
)

type redisStore struct {
	log    logging.FieldLogger
	client *redis.Client
	ttl    time.Duration

	done     chan struct{}
	doneOnce sync.Once
}

func newRedisStore(ctx context.Context, client *redis.Client, logger *logging.Logger, ttl time.Duration) (*redisStore, error) {
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis connection check failed: %w", err)
	}

	s := &redisStore{
		log:    logger,
		client: client,
		ttl:    ttl,
		done:   make(chan struct{}),
	}

	// Start background cleanup of expired set members. With no TTL nothing
	// expires, and a zero ticker would panic.
	if ttl > 0 {
		go s.cleanupExpiredServices(ctx)
	}

	return s, nil
}

// cleanupExpiredServices periodically removes expired service keys from the sets
func (s *redisStore) cleanupExpiredServices(ctx context.Context) {
	ticker := time.NewTicker(s.ttl / 2)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case <-ticker.C:
			s.removeExpiredFromSets(ctx)
		}
	}
}

// removeExpiredFromSets checks all service type sets and removes members whose keys have expired
func (s *redisStore) removeExpiredFromSets(ctx context.Context) {
	// Get all service types
	serviceTypes, err := s.client.SMembers(ctx, serviceTypesSetKey).Result()
	if err != nil {
		s.log.WithError(err).Warn("Failed to get service types for cleanup")
		return
	}

	for _, sType := range serviceTypes {
		setKey := s.serviceTypeSetKey(sType)
		pubKeys, err := s.client.SMembers(ctx, setKey).Result()
		if err != nil {
			s.log.WithError(err).Warnf("Failed to get members of set %s", setKey)
			continue
		}

		for _, pk := range pubKeys {
			key := fmt.Sprintf("%s%s:%s", serviceKeyPrefix, sType, pk)
			exists, err := s.client.Exists(ctx, key).Result()
			if err != nil {
				continue
			}
			if exists == 0 {
				// Key expired, remove from set
				s.setRemoveExpired(ctx, setKey, key, pk)
				s.log.Debugf("Removed expired service %s from set %s", pk, setKey)
			}
		}

		// If set is empty, remove it from service_types
		count, _ := s.client.SCard(ctx, setKey).Result() //nolint: errcheck
		if count == 0 {
			s.client.SRem(ctx, serviceTypesSetKey, sType)
		}
	}
}

// setRemoveExpired takes member out of a set if key is still gone. A visor may have
// registered again since the caller looked.
func (s *redisStore) setRemoveExpired(ctx context.Context, setKey, key, member string) {
	if err := setRemoveExpiredScript.Run(ctx, s.client, []string{setKey, key}, member).Err(); err != nil {
		s.log.WithError(err).Debug("could not remove an expired service from its set")
	}
}

var setRemoveExpiredScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then return 0 end
return redis.call('SREM', KEYS[1], ARGV[1])`)

func (s *redisStore) serviceKey(sType string, addr servicedisc.SWAddr) string {
	return fmt.Sprintf("%s%s:%s", serviceKeyPrefix, sType, addr.PubKey().String())
}

func (s *redisStore) serviceTypeSetKey(sType string) string {
	return fmt.Sprintf("%s%s", serviceKeyPrefix, sType)
}

// visorServicesKey is the per-visor index set of service types the
// visor currently has registered. Members are plain type strings
// (e.g. "vpn", "skysocks", "visor"); combined with the PK they rebuild
// the full serviceKey for MGET.
func (s *redisStore) visorServicesKey(pkHex string) string {
	return "sd:visor-svc:" + pkHex
}

func (s *redisStore) Service(ctx context.Context, sType string, addr servicedisc.SWAddr) (*servicedisc.Service, *servicedisc.HTTPError) {
	key := s.serviceKey(sType, addr)

	data, err := s.client.Get(ctx, key).Bytes()
	if err != nil {
		if err == redis.Nil {
			return nil, &servicedisc.HTTPError{
				HTTPStatus: http.StatusNotFound,
				Err:        "service not found",
			}
		}
		return nil, s.processErr(err, http.StatusInternalServerError)
	}

	var service servicedisc.Service
	if err := json.Unmarshal(data, &service); err != nil {
		return nil, s.processErr(err, http.StatusInternalServerError)
	}

	return &service, nil
}

// mgetChunked issues MGET in bounded batches (mgetChunkSize) and concatenates
// the results in key order, so a large fan-out does not block single-threaded
// redis for the whole batch at once. The returned slice has exactly len(keys)
// entries (nil for missing keys), preserving positional correspondence with
// keys so callers can map results back by index.
func (s *redisStore) mgetChunked(ctx context.Context, keys []string) ([]any, error) {
	values := make([]any, 0, len(keys))
	for _, batch := range chunkKeys(keys, mgetChunkSize) {
		got, err := s.client.MGet(ctx, batch...).Result()
		if err != nil {
			return nil, err
		}
		values = append(values, got...)
	}
	return values, nil
}

// chunkKeys splits keys into consecutive batches of at most size, in order and
// with no key dropped or duplicated, so concatenating the per-batch MGET
// results reproduces the single-MGET result positionally. A non-positive size
// yields a single batch (no chunking).
func chunkKeys(keys []string, size int) [][]string {
	if len(keys) == 0 {
		return nil
	}
	if size <= 0 || len(keys) <= size {
		return [][]string{keys}
	}
	chunks := make([][]string, 0, (len(keys)+size-1)/size)
	for start := 0; start < len(keys); start += size {
		end := min(start+size, len(keys))
		chunks = append(chunks, keys[start:end])
	}
	return chunks
}

func (s *redisStore) Services(ctx context.Context, sType, version, country string) ([]servicedisc.Service, *servicedisc.HTTPError) {
	setKey := s.serviceTypeSetKey(sType)

	pubKeys, err := s.client.SMembers(ctx, setKey).Result()
	if err != nil {
		return nil, s.processErr(err, http.StatusInternalServerError)
	}

	if len(pubKeys) == 0 {
		return []servicedisc.Service{}, nil
	}

	var keys []string
	for _, pk := range pubKeys {
		keys = append(keys, fmt.Sprintf("%s%s:%s", serviceKeyPrefix, sType, pk))
	}

	values, err := s.mgetChunked(ctx, keys)
	if err != nil {
		return nil, s.processErr(err, http.StatusInternalServerError)
	}

	var records []servicedisc.Service
	for i, val := range values {
		if val == nil {
			// Key expired, clean up set (async)
			if i < len(pubKeys) {
				go s.setRemoveExpired(context.WithoutCancel(ctx), setKey, keys[i], pubKeys[i])
			}
			continue
		}

		var service servicedisc.Service
		if err := json.Unmarshal([]byte(val.(string)), &service); err != nil {
			s.log.WithError(err).Warn("Failed to unmarshal service")
			continue
		}

		if version != "" && service.Version != version {
			continue
		}
		if country != "" && (service.Geo == nil || service.Geo.Country != country) {
			continue
		}

		if !service.DisplayNodeIP {
			service.LocalIPs = nil
		}
		service.DisplayNodeIP = false

		records = append(records, service)
	}

	return records, nil
}

func (s *redisStore) UpdateService(ctx context.Context, se *servicedisc.Service) *servicedisc.HTTPError {
	key := s.serviceKey(se.Type, se.Addr)
	setKey := s.serviceTypeSetKey(se.Type)

	data, err := json.Marshal(se)
	if err != nil {
		return s.processErr(err, http.StatusInternalServerError)
	}

	// Always apply TTL so stale services expire when clients stop
	// re-registering. The prior behavior skipped TTL on first-time
	// registrations "for backward compatibility with old visors",
	// which let crashed / offline clients accumulate in Redis
	// forever — same anti-pattern as the dmsg-discovery bug fixed
	// in #2305. Clients refresh their service entry every 90s (see
	// skyenv.ServiceDiscUpdateInterval), so a TTL >= ~2× refresh
	// (configured via --entry-timeout, default 5m) gives safe
	// margin for dropped or slow refreshes.
	pkHex := se.Addr.PubKey().Hex()
	pipe := s.client.Pipeline()
	pipe.Set(ctx, key, data, s.ttl)
	pipe.SAdd(ctx, setKey, se.Addr.PubKey().String())
	pipe.SAdd(ctx, serviceTypesSetKey, se.Type)
	pipe.SAdd(ctx, s.visorServicesKey(pkHex), se.Type)

	if _, err := pipe.Exec(ctx); err != nil {
		return s.processErr(err, http.StatusInternalServerError)
	}

	return nil
}

// UpdateServiceAndHeartbeat combines UpdateService + RecordHeartbeat into
// a single Redis pipeline. This halves the Redis round-trips per service
// registration (from 2 pipelines to 1).
func (s *redisStore) UpdateServiceAndHeartbeat(ctx context.Context, se *servicedisc.Service, version string) *servicedisc.HTTPError {
	key := s.serviceKey(se.Type, se.Addr)
	setKey := s.serviceTypeSetKey(se.Type)

	data, err := json.Marshal(se)
	if err != nil {
		return s.processErr(err, http.StatusInternalServerError)
	}

	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	pkHex := se.Addr.PubKey().Hex()

	pipe := s.client.Pipeline()

	// Service update (4 commands — adds per-visor type index)
	pipe.Set(ctx, key, data, s.ttl)
	pipe.SAdd(ctx, setKey, se.Addr.PubKey().String())
	pipe.SAdd(ctx, serviceTypesSetKey, se.Type)
	pipe.SAdd(ctx, s.visorServicesKey(pkHex), se.Type)

	// Heartbeat (8 commands)
	uptimeKey := sdUptimeKey(pkHex, date)
	pipe.HIncrBy(ctx, uptimeKey, "count", 1)
	pipe.HSet(ctx, uptimeKey, "version", version)
	pipe.HSet(ctx, uptimeKey, "last_seen", now.Unix())
	pipe.Expire(ctx, uptimeKey, 8*24*time.Hour)

	onlineKey := sdUptimeOnlineKey(date)
	pipe.SAdd(ctx, onlineKey, pkHex)
	pipe.Expire(ctx, onlineKey, 8*24*time.Hour)

	tlKey := sdUptimeTimelineKey(pkHex, date)
	pipe.SetBit(ctx, tlKey, currentTimelineSlot(now), 1)
	pipe.Expire(ctx, tlKey, 8*24*time.Hour)

	if _, err := pipe.Exec(ctx); err != nil {
		return s.processErr(err, http.StatusInternalServerError)
	}

	return nil
}

func (s *redisStore) DeleteService(ctx context.Context, sType string, addr servicedisc.SWAddr) *servicedisc.HTTPError {
	key := s.serviceKey(sType, addr)
	setKey := s.serviceTypeSetKey(sType)
	pubKey := addr.PubKey().String()

	pipe := s.client.Pipeline()
	pipe.Del(ctx, key)
	pipe.SRem(ctx, setKey, pubKey)
	pipe.SRem(ctx, s.visorServicesKey(addr.PubKey().Hex()), sType)

	if _, err := pipe.Exec(ctx); err != nil {
		return s.processErr(err, http.StatusInternalServerError)
	}

	return nil
}

// ServicesByPK returns every currently-registered service for the given
// visor PK. Backed by the sd:visor-svc:<pkHex> index set maintained by
// UpdateService / UpdateServiceAndHeartbeat / DeleteService. Types
// whose primary service key has expired via TTL are silently skipped;
// the caller can treat an empty result as "no active services" and
// should not interpret it as an error.
func (s *redisStore) ServicesByPK(ctx context.Context, pk cipher.PubKey) ([]servicedisc.Service, *servicedisc.HTTPError) {
	pkHex := pk.Hex()
	types, err := s.client.SMembers(ctx, s.visorServicesKey(pkHex)).Result()
	if err != nil {
		return nil, s.processErr(err, http.StatusInternalServerError)
	}
	if len(types) == 0 {
		return nil, nil
	}
	addr := servicedisc.NewSWAddr(pk, 0)
	keys := make([]string, 0, len(types))
	for _, t := range types {
		keys = append(keys, s.serviceKey(t, addr))
	}
	vals, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, s.processErr(err, http.StatusInternalServerError)
	}
	out := make([]servicedisc.Service, 0, len(vals))
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok {
			// Primary entry expired; evict the stale index member so
			// the next ServicesByPK doesn't keep reporting it.
			s.client.SRem(ctx, s.visorServicesKey(pkHex), types[i]) //nolint:errcheck
			continue
		}
		var svc servicedisc.Service
		if err := json.Unmarshal([]byte(raw), &svc); err != nil {
			continue
		}
		out = append(out, svc)
	}
	return out, nil
}

func (s *redisStore) CountServiceTypes(ctx context.Context) (uint64, error) {
	count, err := s.client.SCard(ctx, serviceTypesSetKey).Result()
	if err != nil {
		return 0, fmt.Errorf("Redis command returned unexpected error: %w", err)
	}

	if count < 0 {
		return 0, nil
	}
	return uint64(count), nil
}

func (s *redisStore) CountServices(ctx context.Context, serviceType string) (uint64, error) {
	setKey := s.serviceTypeSetKey(serviceType)

	count, err := s.client.SCard(ctx, setKey).Result()
	if err != nil {
		return 0, fmt.Errorf("Redis command returned unexpected error: %w", err)
	}

	if count < 0 {
		return 0, nil
	}
	return uint64(count), nil
}

//nolint:unparam
func (s *redisStore) processErr(err error, status int) *servicedisc.HTTPError {
	if err != nil {
		return &servicedisc.HTTPError{
			HTTPStatus: status,
			Err:        err.Error(),
		}
	}
	return nil
}

func (s *redisStore) Close() (err error) {
	s.doneOnce.Do(func() {
		close(s.done)
	})
	return s.client.Close()
}

// ---- Uptime tracking ----

const (
	sdServiceName            = "sd"
	uptimeHistoryDays        = 7
	expectedHeartbeatsPerDay = float64(24*60*60) / float64(90) // 960
	timelineSlots            = 24 * 60 / 5                     // 288
)

// sdUptimeKey returns the Redis key for a visor's heartbeat hash on a given date.
// Format: "sd:uptime:{pk}:{date}"
func sdUptimeKey(pk, date string) string {
	return fmt.Sprintf("%s:uptime:%s:%s", sdServiceName, pk, date)
}

// sdUptimeOnlineKey returns the Redis key for the daily set of seen visors.
// Format: "sd:uptime:online:{date}"
func sdUptimeOnlineKey(date string) string {
	return fmt.Sprintf("%s:uptime:online:%s", sdServiceName, date)
}

// sdUptimeTimelineKey returns the Redis key for a visor's 288-bit timeline bitmap.
// Format: "sd:uptime:{pk}:{date}:timeline"
func sdUptimeTimelineKey(pk, date string) string {
	return fmt.Sprintf("%s:uptime:%s:%s:timeline", sdServiceName, pk, date)
}

// currentTimelineSlot returns the 0-based 5-minute slot index for the given UTC time (0–287).
func currentTimelineSlot(t time.Time) int64 {
	return int64(t.Hour()*12 + t.Minute()/5)
}

// RecordHeartbeat records a visor heartbeat for uptime tracking.
// Each call increments the daily counter, updates the version/last_seen hash
// fields, adds the PK to today's online set, and sets the current 5-min
// timeline slot.
func (s *redisStore) RecordHeartbeat(ctx context.Context, pk cipher.PubKey, version string) error {
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	pkHex := pk.Hex()
	key := sdUptimeKey(pkHex, date)

	pipe := s.client.Pipeline()

	pipe.HIncrBy(ctx, key, "count", 1)
	pipe.HSet(ctx, key, "version", version)
	pipe.HSet(ctx, key, "last_seen", now.Unix())
	pipe.Expire(ctx, key, 8*24*time.Hour)

	onlineKey := sdUptimeOnlineKey(date)
	pipe.SAdd(ctx, onlineKey, pkHex)
	pipe.Expire(ctx, onlineKey, 8*24*time.Hour)

	tlKey := sdUptimeTimelineKey(pkHex, date)
	pipe.SetBit(ctx, tlKey, currentTimelineSlot(now), 1)
	pipe.Expire(ctx, tlKey, 8*24*time.Hour)

	_, err := pipe.Exec(ctx)
	return err
}

// GetAllVisorSummaries returns uptime summaries for all visors seen in the
// history window via heartbeats.  Online status = UpdateService succeeded (service entry exists).
// v2 adds version + daily uptime percentages; timeline (v3) is added by the
// API layer on-demand via GetDailyTimeline.
func (s *redisStore) GetAllVisorSummaries(ctx context.Context, v2 bool, timeline bool) ([]VisorSummary, error) {
	now := time.Now().UTC()

	// Every visor seen in the history window, so one that is offline now still
	// shows the days it was up. The reward run reads yesterday after midnight.
	pkHexes, err := s.client.SUnion(ctx, sdUptimeOnlineKeysHistory(now)...).Result()
	if err != nil {
		return nil, fmt.Errorf("visors seen: %w", err)
	}

	if len(pkHexes) == 0 {
		return []VisorSummary{}, nil
	}

	result := make([]VisorSummary, 0, len(pkHexes))

	for _, pkHex := range pkHexes {
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(pkHex)); err != nil {
			continue
		}

		// Online = service entry currently exists in Redis (UpdateService sets it
		// with a TTL; it expires when the visor stops sending heartbeats).
		// We check for any service type that uses this PK by searching for any
		// service key pattern.
		online := s.isServiceOnline(ctx, pkHex)

		version := s.versionLatest(ctx, pkHex, now)

		summary := VisorSummary{
			PK:      pk,
			Online:  online,
			Version: version,
		}

		if v2 || timeline {
			if summary.Daily, err = s.getDailyUptime(ctx, pkHex, now); err != nil {
				return nil, fmt.Errorf("uptime of %s: %w", pkHex, err)
			}
		}

		if timeline {
			summary.Timeline = s.GetDailyTimeline(ctx, pkHex, now)
		}

		result = append(result, summary)
	}

	return result, nil
}

// sdUptimeOnlineKeysHistory returns the online set keys for each day of the
// history window, today first.
func sdUptimeOnlineKeysHistory(now time.Time) []string {
	keys := make([]string, 0, uptimeHistoryDays)
	for i := range uptimeHistoryDays {
		keys = append(keys, sdUptimeOnlineKey(now.AddDate(0, 0, -i).Format("2006-01-02")))
	}
	return keys
}

// versionLatest returns the version from the visor's most recent heartbeat
// in the history window, or "" when it sent none.
func (s *redisStore) versionLatest(ctx context.Context, pkHex string, now time.Time) string {
	for i := range uptimeHistoryDays {
		v, err := s.client.HGet(ctx, sdUptimeKey(pkHex, now.AddDate(0, 0, -i).Format("2006-01-02")), "version").Result()
		if err == nil && v != "" {
			return v
		}
	}
	return ""
}

// isServiceOnline checks whether any live service entry exists for the given PK hex.
// A service entry exists when the visor has recently called UpdateService (within TTL).
//
// The previous implementation walked the entire keyspace via SCAN cursor=0
// pattern="service:*:<pk>" COUNT=10. With ~150K keys in production, an
// offline visor's check meant ~15K SCAN round-trips per call — and this is
// invoked once per visor seen today inside refreshUptimesCache, which fires
// every 5 minutes for both v1 and v2 caches. Production redis was spending
// ~33% of its CPU on SCAN alone (~3316 calls/sec).
//
// Now: consult the per-visor service-type index that UpdateService /
// UpdateServiceAndHeartbeat / DeleteService already maintain (see
// visorServicesKey + ServicesByPK). Build the actual service keys and
// resolve in a single multi-key EXISTS. The index can lag primary-key
// TTLs; an existing index member with no live primary just returns false
// here, and ServicesByPK's lazy SREM cleans it up on the next read.
// O(1) Redis round-trips per call regardless of keyspace size.
func (s *redisStore) isServiceOnline(ctx context.Context, pkHex string) bool {
	types, err := s.client.SMembers(ctx, s.visorServicesKey(pkHex)).Result()
	if err != nil || len(types) == 0 {
		return false
	}
	keys := make([]string, len(types))
	for i, t := range types {
		keys[i] = fmt.Sprintf("%s%s:%s", serviceKeyPrefix, t, pkHex)
	}
	n, err := s.client.Exists(ctx, keys...).Result()
	if err != nil {
		return false
	}
	return n > 0
}

// getDailyUptime returns the last 7 days of uptime percentages for a visor.
func (s *redisStore) getDailyUptime(ctx context.Context, pkHex string, now time.Time) (map[string]string, error) {
	daily := make(map[string]string)

	// Pipeline all history days' HGet into ONE round-trip instead of
	// uptimeHistoryDays sequential calls (per-visor cost across the network).
	dates := make([]string, uptimeHistoryDays)
	cmds := make([]*redis.StringCmd, uptimeHistoryDays)
	pipe := s.client.Pipeline()
	for i := range uptimeHistoryDays {
		dates[i] = now.AddDate(0, 0, -i).Format("2006-01-02")
		cmds[i] = pipe.HGet(ctx, sdUptimeKey(pkHex, dates[i]), "count")
	}
	// Missing keys surface as redis.Nil per-command; handled below.
	_, _ = pipe.Exec(ctx) //nolint:errcheck

	for i, cmd := range cmds {
		countStr, err := cmd.Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return nil, err
		}
		count, err := strconv.ParseFloat(countStr, 64)
		if err != nil {
			continue
		}

		pct := (count / expectedHeartbeatsPerDay) * 100
		if pct > 100 {
			pct = 100
		}
		daily[dates[i]] = fmt.Sprintf("%.2f", pct)
	}

	return daily, nil
}

// GetDailyTimeline reads the 288-bit timeline bitmap for each of the last 7 days.
// '.' = heartbeat received in that 5-minute slot, ' ' = missed.
// Only days with at least one heartbeat are included.
func (s *redisStore) GetDailyTimeline(ctx context.Context, pkHex string, now time.Time) map[string]string {
	timelines := make(map[string]string)

	// Fetch every history day's timeline bitmap in ONE MGET and read the bits
	// locally, instead of uptimeHistoryDays × timelineSlots (288) GETBIT
	// commands. Each timeline is a Redis string bitmap (written with SETBIT);
	// MGET returns the raw bytes and we extract the 288 bits in Go. The old
	// per-bit path made GET /uptimes?v=v3 (timeline) hang for the full network
	// (mirrors the dmsg-discovery fix).
	keys := make([]string, uptimeHistoryDays)
	dates := make([]string, uptimeHistoryDays)
	for i := range uptimeHistoryDays {
		dates[i] = now.AddDate(0, 0, -i).Format("2006-01-02")
		keys[i] = sdUptimeTimelineKey(pkHex, dates[i])
	}

	vals, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return timelines
	}

	for i, v := range vals {
		str, ok := v.(string)
		if !ok || str == "" {
			continue
		}
		raw := []byte(str)
		var buf [timelineSlots]byte
		anyFound := false
		for slot := range timelineSlots {
			// Redis bit ordering: offset 0 is the MSB of byte 0 (matches GETBIT).
			byteIdx := slot / 8
			var bit byte
			if byteIdx < len(raw) {
				bit = (raw[byteIdx] >> (7 - uint(slot%8))) & 1
			}
			if bit == 1 {
				buf[slot] = '.'
				anyFound = true
			} else {
				buf[slot] = ' '
			}
		}
		if anyFound {
			timelines[dates[i]] = string(buf[:])
		}
	}

	return timelines
}
