// Package store pkg/deployment/tpd/store/redis_store.go c3-net-discovery
package store

import (
	"context"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

const (
	serviceName = "transport-discovery"
)

type TransportData struct {
	ID         string `json:"id"`
	EdgeA      string `json:"edge_a"`
	EdgeB      string `json:"edge_b"`
	Type       string `json:"type"`
	Label      string `json:"label"`
	LatencyMin int64  `json:"lat_min"`     // Minimum latency in microseconds
	LatencyMax int64  `json:"lat_max"`     // Maximum latency in microseconds
	LatencyAvg int64  `json:"lat_avg"`     // Average latency in microseconds
	Bandwidth  uint64 `json:"bandwidth"`   // Total bytes (sent + recv)
	LastUpdate int64  `json:"last_update"` // Unix timestamp of last update
}

// LatencyRecord is the lat:<id> snapshot, kept apart from the tp: blob so a registration lapse
// keeps it. Values are microseconds and the last writer wins.
type LatencyRecord struct {
	Min       int64 `json:"min"` // microseconds
	Max       int64 `json:"max"` // microseconds
	Avg       int64 `json:"avg"` // microseconds
	UpdatedAt int64 `json:"updated_at"`
}

// latencyTTL is how long latency outlives its last report. An hour rides out a missed report
// cycle, and longer keeps over a million keys for transports long gone.
const latencyTTL = time.Hour

// ThroughputRecord is the peak goodput stored at tput:<id>, the max over both edges. It has
// latency's retention and is independent of the registration blob.
type ThroughputRecord struct {
	Bps       float64 `json:"bps"`
	UpdatedAt int64   `json:"updated_at"`
}

// throughputTTL mirrors latencyTTL: the peak-goodput record describes a
// transport that is up.
const throughputTTL = latencyTTL

type redisStore struct {
	client      *redis.Client
	ttl         time.Duration
	log         *logging.Logger
	pkCache     *pubKeyCache
	edgeCache   *edgeEntriesCache
	allTpsCache *allTransportsCache
	bwIndex     *bwIndexCache
	// beats keeps transport heartbeats to one write per timeline slot.
	beats transportBeatMemo
	// today keeps today's per-transport metrics current (today_metrics.go).
	today todayMetrics
	// live is the in-memory transport set, on in the writing process (live_set.go).
	live liveSet
	// leafArchive keeps settled metrics leaves on disk (leaf_archive.go).
	leafArchive string
	// uptimeArchive keeps settled per-transport uptime timelines on disk
	// (tp_timeline_archive.go).
	uptimeArchive string
	// archivedTimelineDays caches the dates known to be archived.
	archivedTimelineDays sync.Map
	// archived caches decoded archived days for older bandwidth (bw_archive.go).
	archived archivedDayCache
}

func newRedisStore(ctx context.Context, addr, password string, poolSize int, ttl time.Duration, logger *logging.Logger) (*redisStore, error) {
	opt, err := redis.ParseURL(addr)
	if err != nil {
		return nil, fmt.Errorf("addr: %w", err)
	}

	opt.Password = password

	if poolSize != 0 {
		opt.PoolSize = poolSize
	}

	opt.MinIdleConns = poolSize / 2
	opt.MaxConnAge = 30 * time.Minute
	opt.PoolTimeout = 10 * time.Second
	opt.IdleTimeout = 5 * time.Minute
	opt.IdleCheckFrequency = 1 * time.Minute
	opt.DialTimeout = 5 * time.Second
	opt.ReadTimeout = 5 * time.Second
	opt.WriteTimeout = 5 * time.Second

	redisCl := redis.NewClient(opt)

	err = netutil.NewRetrier(logger, netutil.DefaultInitBackoff, netutil.DefaultMaxBackoff, 10, netutil.DefaultFactor).Do(ctx, func() error {
		_, err = redisCl.Ping(ctx).Result()
		return err
	})
	if err != nil {
		return nil, err
	}

	return &redisStore{
		client:      redisCl,
		ttl:         ttl,
		log:         logger,
		pkCache:     newPubKeyCache(defaultPubKeyCacheCap),
		edgeCache:   newEdgeEntriesCache(defaultEdgeEntriesCacheCap, defaultEdgeEntriesCacheTTL),
		allTpsCache: newAllTransportsCache(defaultAllTransportsCacheTTL),
		bwIndex:     newBWIndexCache(bwIndexTTL),
	}, nil
}
func (s *redisStore) Close() {
	if err := s.client.Close(); err != nil {
		s.log.WithError(err).Warn("Failed to close Redis client")
	}
}

const timelineSlots = 24 * 60 / 5
const uptimeHistoryDays = 7

// Transport uptime is the share of the day's timelineSlots whose timeline
// bit is set: exact, however many paths report the transport.

// expectedVisorHeartbeatsPerDay divides visor uptime. Visors beat every 5 min (see
// pkg/visor/init_services.go), and the 90 s transport figure would score them 30%.
const expectedVisorHeartbeatsPerDay = float64(24*60*60) / float64(5*60) // 288

// maxHeartbeatBackfillSlots caps the missed 5-minute slots one heartbeat backfills. 30 min
// covers dropped ticks without crediting a real absence.
const maxHeartbeatBackfillSlots = 6

// backfillStartSlot returns the first slot a heartbeat sets. Delivery is flaky, so a short
// same-day gap is backfilled, and a longer one is a real absence.
func backfillStartSlot(now, prev time.Time, prevSeen int64) int64 {
	curSlot := currentTimelineSlot(now)
	if prevSeen <= 0 || prev.Format("2006-01-02") != now.Format("2006-01-02") {
		return curSlot
	}
	if prevSlot := currentTimelineSlot(prev); prevSlot < curSlot && curSlot-prevSlot <= maxHeartbeatBackfillSlots {
		return prevSlot + 1 // prevSlot was already set by the earlier heartbeat
	}
	return curSlot
}

// visorVersionPattern covers release, git describe and pseudo versions.
var visorVersionPattern = regexp.MustCompile(`^[0-9A-Za-z.+_-]{0,64}$`)

// visorVersionValid reports whether a version a visor sent about itself may be
// stored. Web pages show it.
func visorVersionValid(version string) bool {
	return visorVersionPattern.MatchString(version)
}

func (s *redisStore) RecordHeartbeat(ctx context.Context, pk cipher.PubKey, version string) error {
	if !visorVersionValid(version) {
		version = ""
	}
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	pkHex := pk.Hex()
	key := uptimeKey(pkHex, date)
	tlKey := uptimeTimelineKey(pkHex, date)
	curSlot := currentTimelineSlot(now)

	// Set the current slot, plus any bounded backfill of slots missed since the
	// previous heartbeat (flaky delivery — see backfillStartSlot).
	startSlot := curSlot
	if prevSeen, err := s.client.HGet(ctx, key, "last_seen").Int64(); err == nil {
		startSlot = backfillStartSlot(now, time.Unix(prevSeen, 0).UTC(), prevSeen)
	}

	pipe := s.client.Pipeline()

	// Increment heartbeat count for today
	pipe.HIncrBy(ctx, key, "count", 1)
	// Update version and last_seen
	pipe.HSet(ctx, key, "version", version)
	pipe.HSet(ctx, key, "last_seen", now.Unix())
	// Set TTL: keep for 8 days (7 days history + buffer)
	pipe.Expire(ctx, key, 8*24*time.Hour)

	// Track this visor in today's online set
	pipe.SAdd(ctx, uptimeOnlineKey(date), pkHex)
	pipe.Expire(ctx, uptimeOnlineKey(date), 8*24*time.Hour)

	// Set the current slot and any backfill. SetBit is idempotent, so concurrent heartbeats are
	// harmless.
	for slot := startSlot; slot <= curSlot; slot++ {
		pipe.SetBit(ctx, tlKey, slot, 1)
	}
	pipe.Expire(ctx, tlKey, 8*24*time.Hour)

	if _, err := pipe.Exec(ctx); err != nil {
		// Log at Warn because callers treat heartbeats as best effort, and a lasting failure here
		// silently loses uptime data that rewards depend on.
		s.log.WithError(err).Warn("RecordHeartbeat: failed to persist visor heartbeat (uptime/reward data lost for this tick)")
		return err
	}
	return nil
}

const minP2PTransportsOnline = 2

// onlineThresholdTP is how recent a transport's heartbeat must be to count as online. It
// covers a 5-minute slot plus a report interval.
const onlineThresholdTP = 10 * time.Minute
