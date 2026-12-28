// Package api pkg/deployment/tpd/api/cxo_stats_publisher.go c3-net-discovery
//
// Small aggregate feed: stats/network, stats/versions, stats/daily. Samples are partial
// after a restart, so complete ones are held up to statsIncompleteHoldover (#4513).
package api

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Published paths. Exported so visor-side subscribers don't have to
// duplicate the strings.
const (
	// StatsPathNetwork carries the network-wide transport aggregate
	// (the GET /all-transports/stats shape plus a completeness stamp).
	StatsPathNetwork = "stats/network"
	// StatsPathVersions carries the fleet version histogram (the
	// GET /version shape plus a completeness stamp).
	StatsPathVersions = "stats/versions"
	// StatsPathDaily carries the daily aggregate over statsDailyDays in the GET /metric shape
	// plus a completeness stamp.
	StatsPathDaily = "stats/daily"
)

// statsPublishInterval is the recompute cadence. Both bodies come from warm caches, so 12s
// keeps charts live at little cost.
const statsPublishInterval = 12 * time.Second

const (
	// statsDailyDays is the stats/daily window, matching the metrics feed's day leaves.
	statsDailyDays = 30

	// statsDailyInterval is how often the daily aggregate is refreshed. It is slow because the
	// store read is costly and daily totals move slowly.
	statsDailyInterval = 5 * time.Minute
)

// Completeness-judgment tunables. See completenessTracker.
const (
	// statsTrailingWindow is how long the peak is remembered, wide enough to span several refill
	// sawteeth (#4513).
	statsTrailingWindow = 15 * time.Minute

	// statsCompleteRatio is the fraction of the trailing peak a sample needs to be complete,
	// well clear of ordinary churn (#4513).
	statsCompleteRatio = 0.9

	// statsWarmup marks all early samples complete=false, or the refill after start would set
	// the peak and certify itself.
	statsWarmup = 2 * time.Minute

	// statsIncompleteHoldover bounds how long a last complete sample is held over partial ones.
	statsIncompleteHoldover = 5 * time.Minute
)

// Confidence values stamped on a published body.
const (
	// ConfidenceSettled means the sample reached statsCompleteRatio of
	// the trailing peak — safe to chart as an absolute count.
	ConfidenceSettled = "settled"
	// ConfidenceRefilling means the sample is well below the trailing peak, likely read
	// mid-rebuild (#4513). Treat it as a lower bound.
	ConfidenceRefilling = "refilling"
	// ConfidenceWarmup means the publisher has not observed long
	// enough to have a trustworthy peak to judge against.
	ConfidenceWarmup = "warmup"
)

// NetworkStats is the body at StatsPathNetwork, the store.TransportSummary fields of
// GET /all-transports/stats plus the completeness stamp (#4513).
type NetworkStats struct {
	Total        int            `json:"total_transports"`
	ByType       map[string]int `json:"by_type"`
	UniqueVisors int            `json:"unique_visors"`

	// Partial and MissingBatches say the store read was short (see store.TransportSummary),
	// which the trailing-peak heuristic can miss.
	Partial        bool `json:"partial,omitempty"`
	MissingBatches int  `json:"missing_batches,omitempty"`

	ObservedAt time.Time `json:"observed_at"`
	Complete   bool      `json:"complete"`
	Confidence string    `json:"confidence"`
	// TrailingPeak is the highest total_transports in the last TrailingWindowSeconds, so
	// consumers can apply their own threshold.
	TrailingPeak          int `json:"trailing_peak_transports"`
	TrailingWindowSeconds int `json:"trailing_window_seconds"`
}

// VersionStats is the body at StatsPathVersions, the GET /version body plus its own stamp,
// since it comes from the uptime cache.
type VersionStats struct {
	Versions map[string]int `json:"versions"`
	Visors   int            `json:"visors"`

	ObservedAt time.Time `json:"observed_at"`
	Complete   bool      `json:"complete"`
	Confidence string    `json:"confidence"`
	// TrailingPeak is the highest visor count seen in the last
	// TrailingWindowSeconds.
	TrailingPeak          int `json:"trailing_peak_visors"`
	TrailingWindowSeconds int `json:"trailing_window_seconds"`
}

// DailyStats is the body at StatsPathDaily, store.NetworkMetricResponse plus the
// transport-set stamp, so quiet days are not flagged partial.
type DailyStats struct {
	Daily      []store.DailyAggregate     `json:"daily"`
	Cumulative *store.CumulativeAggregate `json:"cumulative"`

	// Days is the window requested from the store. TPD returns only the
	// history it holds, so len(Daily) may be shorter.
	Days int `json:"days"`

	ObservedAt time.Time `json:"observed_at"`
	Complete   bool      `json:"complete"`
	Confidence string    `json:"confidence"`
	// TrailingPeak is the transport-count peak the sample was judged against, as in
	// stats/network.
	TrailingPeak          int `json:"trailing_peak_transports"`
	TrailingWindowSeconds int `json:"trailing_window_seconds"`
}

// StatsCXOPublisher publishes the network-aggregate bodies, gating each
// against a completeness tracker. Closed by Close.
type StatsCXOPublisher struct {
	api *API
	pub *treestore.Publisher
	log *logging.Logger

	cancel context.CancelFunc
	done   chan struct{}

	// Trackers and holdover state are touched only from the publish
	// loop, which is single-goroutine; no lock needed for them.
	transports completenessTracker
	visors     completenessTracker
	heldSince  map[string]time.Time

	// lastTransportVerdict is the latest transport-set judgment, reused to stamp stats/daily.
	lastTransportVerdict completenessVerdict
	// lastDailyAt is set on attempt, not success, so a store error does not retry the 30-day
	// query on every tick.
	lastDailyAt time.Time
	// dailyByDate holds each day's aggregate as last read while open. Settled days are final,
	// so only open days are read again.
	dailyByDate map[string]store.DailyAggregate

	// putFn writes one gzipped leaf, s.pub.Put in production, and lets tests run the publish
	// path without a DMSG client.
	putFn func(path string, body []byte) error

	mu        sync.Mutex
	lastError error
}

// StartStatsCXOPublisher starts a publisher any subscriber may read. It is best-effort, so
// log an error and continue, as HTTP stays the source of truth.
func StartStatsCXOPublisher(ctx context.Context, api *API, dmsgC *dmsg.Client, sk cipher.SecKey, logger logging.FieldLogger) (*StatsCXOPublisher, error) {
	log := logging.MustGetLogger("tpd-cxo-stats-pub")

	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: dmsgC}, sk, treestore.PubConfig{
		Logger:     log,
		InMemoryDB: true, // recomputed from the in-RAM caches each tick
		DmsgPort:   skyenv.DmsgTPDStatsCXOPort,
	})
	if err != nil {
		return nil, err
	}
	// nil allowlist = open feed (any subscriber accepted).
	pub.SetAllowlist(nil)

	pubCtx, cancel := context.WithCancel(ctx)
	sp := &StatsCXOPublisher{
		api:        api,
		pub:        pub,
		log:        log,
		cancel:     cancel,
		done:       make(chan struct{}),
		transports: newCompletenessTracker(time.Now()),
		visors:     newCompletenessTracker(time.Now()),
		heldSince:  make(map[string]time.Time),
		// Before any observation the verdict is "warmup", not an empty confidence string.
		lastTransportVerdict: completenessVerdict{confidence: ConfidenceWarmup},
	}
	sp.putFn = pub.Put
	if logger != nil {
		logger.WithField("feed_pk", pub.Feed()).WithField("dmsg_port", skyenv.DmsgTPDStatsCXOPort).
			Info("CXO stats publisher running")
	}
	go sp.loop(pubCtx)
	return sp, nil
}

// FeedPK returns the publisher's feed PK (TPD's own PK). Subscribers
// connect to this PK at port skyenv.DmsgTPDStatsCXOPort.
func (s *StatsCXOPublisher) FeedPK() cipher.PubKey { return s.pub.Feed() }

// Close stops the ticker and tears down the publisher.
func (s *StatsCXOPublisher) Close() error {
	if s.cancel != nil {
		s.cancel()
	}
	<-s.done
	return s.pub.Close()
}

func (s *StatsCXOPublisher) loop(ctx context.Context) {
	defer close(s.done)

	// Publish at once so a new subscriber need not wait a tick. It is stamped warmup.
	s.publishOnce(ctx)

	t := time.NewTicker(statsPublishInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.publishOnce(ctx)
		}
	}
}

// publishOnce writes one round. publishNetwork runs first because it
// sets the transport-set verdict publishDaily stamps its body with.
func (s *StatsCXOPublisher) publishOnce(ctx context.Context) {
	now := time.Now().UTC()
	s.publishNetwork(ctx, now)
	s.publishVersions(now)
	if s.lastDailyAt.IsZero() || now.Sub(s.lastDailyAt) >= statsDailyInterval {
		s.lastDailyAt = now
		s.publishDaily(ctx, now)
	}
}

// publishNetwork writes StatsPathNetwork from the same source as
// GET /all-transports/stats, so the numbers agree.
func (s *StatsCXOPublisher) publishNetwork(ctx context.Context, now time.Time) {
	summary := s.networkSummary(ctx)
	if summary == nil {
		return
	}
	verdict := s.transports.observe(now, summary.Total)
	s.lastTransportVerdict = verdict
	// A partial store read is a known undercount, so it counts as incomplete even if the
	// trailing peak says settled.
	complete := verdict.complete && !summary.Partial
	body := NetworkStats{
		Total:                 summary.Total,
		ByType:                summary.ByType,
		UniqueVisors:          summary.UniqueVisors,
		Partial:               summary.Partial,
		MissingBatches:        summary.MissingBatches,
		ObservedAt:            now,
		Complete:              complete,
		Confidence:            verdict.confidence,
		TrailingPeak:          verdict.peak,
		TrailingWindowSeconds: int(statsTrailingWindow / time.Second),
	}
	s.put(StatsPathNetwork, body, complete, now)
}

// networkSummary picks the source like getAllTransportsStats, warm cache first, and includes
// self-transports, the endpoint's default.
func (s *StatsCXOPublisher) networkSummary(ctx context.Context) *store.TransportSummary {
	if entries := s.api.getTransportsFromCache(true); entries != nil {
		summary := &store.TransportSummary{ByType: make(map[string]int)}
		uniqueVisors := make(map[cipher.PubKey]struct{})
		for _, entry := range entries {
			summary.Total++
			summary.ByType[string(entry.Type)]++
			for _, edge := range entry.Edges {
				uniqueVisors[edge] = struct{}{}
			}
		}
		summary.UniqueVisors = len(uniqueVisors)
		return summary
	}
	summary, err := s.api.store.GetTransportSummary(ctx, true)
	if err != nil {
		s.log.WithError(err).Debug("network stats summary failed; will retry next tick")
		s.recordError(err)
		return nil
	}
	return summary
}

// publishVersions writes StatsPathVersions from the same uptime cache
// GET /version reads, with no online filter (the endpoint's default).
func (s *StatsCXOPublisher) publishVersions(now time.Time) {
	uptimes := s.api.getUptimesFromCache()
	versions := make(map[string]int, 32)
	for _, vs := range uptimes {
		version := vs.Version
		if version == "" {
			version = "unknown"
		}
		versions[version]++
	}
	verdict := s.visors.observe(now, len(uptimes))
	body := VersionStats{
		Versions:              versions,
		Visors:                len(uptimes),
		ObservedAt:            now,
		Complete:              verdict.complete,
		Confidence:            verdict.confidence,
		TrailingPeak:          verdict.peak,
		TrailingWindowSeconds: int(statsTrailingWindow / time.Second),
	}
	s.put(StatsPathVersions, body, verdict.complete, now)
}

// publishDaily writes StatsPathDaily from the same store call as GET /metric, so the two
// series cannot disagree.
func (s *StatsCXOPublisher) publishDaily(ctx context.Context, now time.Time) {
	// Read the whole window once, then only days that can still change.
	days := store.OpenMetricsDays(now)
	if len(s.dailyByDate) == 0 {
		days = statsDailyDays
	}
	resp, err := s.api.store.GetNetworkMetrics(ctx, store.MetricsQuery{
		Days:      days,
		Live:      "all",
		Bandwidth: true,
		Latency:   true,
	})
	if err != nil {
		s.log.WithError(err).Debug("daily aggregate query failed; will retry next cycle")
		s.recordError(err)
		return
	}
	// An empty series is not news, it is a store that has not answered.
	// Publishing it would overwrite a good body with nothing.
	if resp == nil {
		return
	}
	daily, cumulative := s.foldDaily(now, resp.Daily)
	if len(daily) == 0 {
		return
	}
	verdict := s.lastTransportVerdict
	body := DailyStats{
		Daily:                 daily,
		Cumulative:            cumulative,
		Days:                  statsDailyDays,
		ObservedAt:            now,
		Complete:              verdict.complete,
		Confidence:            verdict.confidence,
		TrailingPeak:          verdict.peak,
		TrailingWindowSeconds: int(statsTrailingWindow / time.Second),
	}
	s.put(StatsPathDaily, body, verdict.complete, now)
}

// put gzips and writes a body. It drops a partial sample while a complete one is newer than
// statsIncompleteHoldover, after which it goes out marked complete=false.
func (s *StatsCXOPublisher) put(path string, body any, complete bool, now time.Time) {
	if !complete {
		if held, ok := s.heldSince[path]; ok && now.Sub(held) < statsIncompleteHoldover {
			s.log.WithField("path", path).Debug("holding last complete stats sample; this one looks partial")
			return
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		s.log.WithError(err).WithField("path", path).Warn("stats marshal failed")
		s.recordError(err)
		return
	}
	// gzip before Put, as CXO stores bytes verbatim. Subscribers auto-detect (cxoutils.Gunzip).
	if err := s.putFn(path, cxoutils.Gzip(raw)); err != nil {
		s.log.WithError(err).WithField("path", path).Warn("stats publisher Put failed")
		s.recordError(err)
		return
	}
	if complete {
		s.heldSince[path] = now
	} else {
		// An incomplete sample now stands, so there is no complete one left to hold.
		delete(s.heldSince, path)
	}
}

func (s *StatsCXOPublisher) recordError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastError = err
}

// LastError returns the most recent error encountered by the publish
// loop, or nil if the last tick succeeded for both paths.
func (s *StatsCXOPublisher) LastError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastError
}

// completenessVerdict is one sample's judgment.
type completenessVerdict struct {
	complete   bool
	confidence string
	peak       int
}

// completenessSample is one remembered observation.
type completenessSample struct {
	at    time.Time
	value int
}

// completenessTracker judges a sample against a trailing peak to spot refills (#4513),
// which also follows a real shrink down. Not safe for concurrent use.
type completenessTracker struct {
	started time.Time
	samples []completenessSample
}

func newCompletenessTracker(started time.Time) completenessTracker {
	return completenessTracker{started: started}
}

// observe records a sample and returns its verdict.
func (c *completenessTracker) observe(now time.Time, value int) completenessVerdict {
	cutoff := now.Add(-statsTrailingWindow)
	kept := c.samples[:0]
	for _, s := range c.samples {
		if !s.at.Before(cutoff) {
			kept = append(kept, s)
		}
	}
	c.samples = append(kept, completenessSample{at: now, value: value})

	peak := 0
	for _, s := range c.samples {
		if s.value > peak {
			peak = s.value
		}
	}

	switch {
	case now.Sub(c.started) < statsWarmup:
		return completenessVerdict{complete: false, confidence: ConfidenceWarmup, peak: peak}
	case float64(value) >= float64(peak)*statsCompleteRatio:
		return completenessVerdict{complete: true, confidence: ConfidenceSettled, peak: peak}
	default:
		return completenessVerdict{complete: false, confidence: ConfidenceRefilling, peak: peak}
	}
}

// Publisher returns the underlying feed publisher, for introspection.
func (x *StatsCXOPublisher) Publisher() *treestore.Publisher { return x.pub }

// foldDaily records the days read, drops those outside the window and returns the series,
// newest first, with cumulative totals.
func (s *StatsCXOPublisher) foldDaily(now time.Time, read []store.DailyAggregate) ([]store.DailyAggregate, *store.CumulativeAggregate) {
	if s.dailyByDate == nil {
		s.dailyByDate = make(map[string]store.DailyAggregate, statsDailyDays)
	}
	for _, d := range read {
		s.dailyByDate[d.Date] = d
	}
	window := store.MetricsWindowDates(now, statsDailyDays)
	inWindow := make(map[string]bool, len(window))
	daily := make([]store.DailyAggregate, 0, len(window))
	cumulative := &store.CumulativeAggregate{ByType: make(map[string]*store.TypeMetricAggregate)}
	for _, date := range window {
		inWindow[date] = true
		d, ok := s.dailyByDate[date]
		if !ok {
			continue
		}
		daily = append(daily, d)
		cumulative.Bandwidth += d.Bandwidth
		for t, a := range d.ByType {
			if cumulative.ByType[t] == nil {
				cumulative.ByType[t] = &store.TypeMetricAggregate{}
			}
			cumulative.ByType[t].Bandwidth += a.Bandwidth
		}
	}
	for date := range s.dailyByDate {
		if !inWindow[date] {
			delete(s.dailyByDate, date)
		}
	}
	return daily, cumulative
}
