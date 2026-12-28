// Package api pkg/deployment/tpd/api/cxo_metrics_publisher.go c3-net-discovery
//
// Metrics feed with one gzipped JSON leaf per day, metrics/day/<YYYY-MM-DD>, split into
// parts when needed. A Put over skyobject MaxObjectSize (16 MB) kills the whole feed.
package api

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/fastjson"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// fastJSON is the shared codec. The metrics feed marshals one record per
// transport per day; encoding/json takes about 30 ms for 13000 records here.
var fastJSON = fastjson.JSON

const (
	// metricsWindowDays is how many days the feed carries, the hvui's longest window, inside the
	// 35-day TTL on the bw:daily:* keys.
	metricsWindowDays = 30

	// metricsTick is how often today's leaf is rebuilt. Telemetry arrives at most every 15
	// minutes (telemetryApplyEvery), so faster ticks mostly republish the same numbers.
	metricsTick = 5 * time.Minute

	// legacyMetricsPrefix is the old metrics/days/<n> sub-tree, pruned at startup so a
	// persistent DB cannot serve a stale window forever.
	legacyMetricsPrefix = "metrics/days"
)

// MetricsCXOPublisher recomputes the /metrics aggregate and publishes one leaf per day. The
// API owns it, and Close stops it.
type MetricsCXOPublisher struct {
	api *API
	pub *treestore.Publisher
	log *logging.Logger

	cancel context.CancelFunc
	done   chan struct{}

	// parts records each published date's part count (0 = single leaf), to retire old leaves.
	// Only the publish loop touches it.
	parts map[string]int

	// unsaved holds each open day's last published body until it settles and is saved. Only the
	// publish loop touches it.
	unsaved map[string][][]byte

	// final holds the days whose unsaved body was built after they closed. A day is
	// saved only then, as reports for it arrive until it closes.
	final map[string]bool

	// now is the clock, time.Now when nil.
	now func() time.Time

	mu        sync.Mutex
	lastError error
	// published is the dates of m.parts, newest first, for PublishedDays.
	published []string
}

// StartMetricsCXOPublisher starts a publisher any subscriber may read. It is best-effort, so
// log an error and continue, as HTTP /metrics stays the source of truth.
func StartMetricsCXOPublisher(ctx context.Context, api *API, dmsgC *dmsg.Client, sk cipher.SecKey, logger logging.FieldLogger) (*MetricsCXOPublisher, error) {
	log := logging.MustGetLogger("tpd-cxo-metrics-pub")

	// Keep the store on disk, or 30 days of leaves would sit in the heap twice.
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: dmsgC}, sk, metricsPubConfig(log, api.backupPath))
	if err != nil {
		return nil, err
	}
	// nil allowlist = open feed (any subscriber accepted).
	pub.SetAllowlist(nil)

	pubCtx, cancel := context.WithCancel(ctx)
	mp := &MetricsCXOPublisher{
		api:    api,
		pub:    pub,
		log:    log,
		cancel: cancel,
		done:   make(chan struct{}),
		parts:  make(map[string]int),

		unsaved: make(map[string][][]byte),
		final:   make(map[string]bool),
	}
	if logger != nil {
		logger.WithField("feed_pk", pub.Feed()).WithField("dmsg_port", skyenv.DmsgTPDMetricsCXOPort).
			Info("CXO metrics publisher running")
	}
	go mp.loop(pubCtx)
	return mp, nil
}

// metricsPubConfig keeps the store under dataPath/cxo-metrics, or in memory without one.
// Settled days are read back from the store, not held in the heap too.
func metricsPubConfig(log *logging.Logger, dataPath string) treestore.PubConfig {
	conf := treestore.PubConfig{Logger: log, InMemoryDB: true, DmsgPort: skyenv.DmsgTPDMetricsCXOPort, DropPublishedLeaves: true}
	if dataPath != "" {
		conf.InMemoryDB, conf.DataDir = false, filepath.Join(dataPath, "cxo-metrics")
	}
	return conf
}

// FeedPK returns the feed PK, which is TPD's own. Subscribers connect on
// skyenv.DmsgTPDMetricsCXOPort.
func (m *MetricsCXOPublisher) FeedPK() cipher.PubKey { return m.pub.Feed() }

// Close stops the ticker and tears down the publisher.
func (m *MetricsCXOPublisher) Close() error {
	if m.cancel != nil {
		m.cancel()
	}
	<-m.done
	return m.pub.Close()
}

// loop drives both cadences from one goroutine, so the per-date state needs no lock and
// publishes never interleave.
func (m *MetricsCXOPublisher) loop(ctx context.Context) {
	defer close(m.done)

	if err := m.pub.PrunePrefix(legacyMetricsPrefix); err != nil {
		m.log.WithError(err).Debug("could not prune the legacy metrics/days sub-tree")
	}

	// Publish the whole window once immediately so a subscriber that
	// connects shortly after TPD starts gets history without waiting.
	m.publish(ctx, true)

	t := time.NewTicker(metricsTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.publish(ctx, false)
		}
	}
}

// maxPublishBody bounds a gzipped body, leaving room below skyobject's 16 MB MaxObjectSize
// for CXO's encoding overhead.
const maxPublishBody = 12 * 1024 * 1024

// publish writes the day leaves and retires old ones. A settled day is computed once, and
// each tick reads only the open days (store.OpenMetricsDays).
func (m *MetricsCXOPublisher) publish(ctx context.Context, full bool) {
	now := time.Now()
	if m.now != nil {
		now = m.now()
	}
	now = now.UTC()
	window := store.MetricsWindowDates(now, metricsWindowDays)
	open := store.OpenMetricsDays(now)
	days := open
	have := map[string]bool{}
	if full {
		// Publish saved settled days one at a time to spare the heap. Read the whole window only if
		// one is missing.
		have = m.publishSaved(ctx, window[open:], window)
		if len(have) < len(window)-open {
			days = metricsWindowDays
		}
	}
	for i, date := range window {
		if _, ok := m.unsaved[date]; ok && i >= open && !m.final[date] {
			days = max(days, i+1)
		}
	}
	metrics, err := m.fetch(ctx, days)
	if err != nil {
		// Warn, not Debug, because a fetch that keeps failing makes the feed unusable unnoticed.
		m.log.WithError(err).WithField("days", days).Warn("metrics fetch failed; will retry next tick")
		m.recordError(err)
		return
	}

	// One day at a time, since pivoting the window whole holds a second copy
	// of every record beside the first.
	fresh := window[:days]
	bodies := make(map[string][][]byte, len(fresh))
	perDay := make(map[string]int, len(fresh))
	for _, date := range fresh {
		if have[date] {
			continue
		}
		recs := store.PivotDay(metrics, date, window[0])
		perDay[date] = len(recs)
		parts, gerr := gzipPartsFrom(recs, maxPublishBody, m.parts[date])
		if gerr != nil {
			m.log.WithError(gerr).WithField("date", date).Warn("metrics marshal failed")
			m.recordError(gerr)
			return
		}
		bodies[date] = parts
	}
	if days > open {
		m.log.WithField("transports", len(metrics)).WithField("per_day", perDay).Info("Rebuilt the metrics window")
	}

	// The whole window, so settled days are kept (planDayOps leaves a date
	// with no body untouched) and days that left it are retired.
	ops, next := planDayOps(bodies, window, m.parts, true)
	if err := m.pub.PutBatch(ops); err != nil {
		m.log.WithError(err).Warn("publisher PutBatch failed")
		m.recordError(err)
		return
	}
	m.setParts(next)
	// Only the days built here are settled; the saved ones are saved already.
	for _, date := range window[open:days] {
		if _, built := bodies[date]; built {
			m.final[date] = true
		}
	}
	m.settle(ctx, bodies, window[:open])
}

// publishSaved publishes saved leaves of the settled dates, one day at a time, and returns
// those published. A day with no good saved leaf is left out.
func (m *MetricsCXOPublisher) publishSaved(ctx context.Context, dates, window []string) map[string]bool {
	have := make(map[string]bool, len(dates))
	for _, date := range dates {
		got := m.loadSettled(ctx, []string{date})
		parts, ok := got[date]
		if !ok {
			continue
		}
		ops, next := planDayOps(map[string][][]byte{date: parts}, window, m.parts, false)
		if err := m.pub.PutBatch(ops); err != nil {
			m.log.WithError(err).WithField("date", date).Warn("publisher PutBatch failed")
			m.recordError(err)
			continue
		}
		m.setParts(next)
		have[date] = true
		// The tree holds a copy until it is published; wait for that so the
		// next day's copy does not pile on top of it.
		if err := m.pub.Flush(); err != nil {
			m.log.WithError(err).WithField("date", date).Debug("flush after a saved metrics day")
		}
	}
	return have
}

// planDayOps builds the PutBatch and next part counts. Deletes go first, or a leaf/sub-tree
// switch gives ErrPathConflict. prune also drops days outside the window.
func planDayOps(bodies map[string][][]byte, dates []string, prev map[string]int, prune bool) (ops []treestore.PutOp, next map[string]int) {
	next = make(map[string]int, len(prev)+len(dates))
	maps.Copy(next, prev)

	inWindow := make(map[string]bool, len(dates))
	var deletes, puts []treestore.PutOp
	for _, date := range dates {
		inWindow[date] = true
		bs := bodies[date]
		if len(bs) == 0 {
			continue
		}
		// Each day is a sub-tree, so a settled day is published once. An older publisher's single
		// leaf must be deleted before parts can land.
		if prev[date] == 0 {
			deletes = append(deletes, treestore.PutOp{Path: store.MetricsDayPath(date)})
		}
		for i, b := range bs {
			puts = append(puts, treestore.PutOp{Path: store.MetricsDayPartPath(date, i), Value: b})
		}
		// Delete leftover higher parts, or a reader stitching by prefix serves records that no
		// longer exist.
		for i := len(bs); i < prev[date]; i++ {
			deletes = append(deletes, treestore.PutOp{Path: store.MetricsDayPartPath(date, i)})
		}
		next[date] = len(bs)
	}

	if prune {
		for date, n := range next {
			if inWindow[date] {
				continue
			}
			if n == 0 {
				deletes = append(deletes, treestore.PutOp{Path: store.MetricsDayPath(date)})
			}
			for i := range n {
				deletes = append(deletes, treestore.PutOp{Path: store.MetricsDayPartPath(date, i)})
			}
			delete(next, date)
		}
		// Sort the deletes so map order cannot vary the op sequence between runs.
		sortOpsByPath(deletes)
	}

	return append(deletes, puts...), next
}

func sortOpsByPath(ops []treestore.PutOp) {
	slices.SortFunc(ops, func(a, b treestore.PutOp) int {
		return cmp.Compare(a.Path, b.Path)
	})
}

// gzipParts encodes a day as gzipped JSON arrays of at most max bytes each. It splits only
// when the compressed day will not fit one CXO object.
func gzipParts(metrics []store.TransportMetric, max int) ([][]byte, error) {
	return gzipPartsFrom(metrics, max, 0)
}

// gzipPartsFrom is gzipParts for a day last published in prev parts. It splits that way
// first and compresses the whole again only if fewer parts are now needed.
func gzipPartsFrom(metrics []store.TransportMetric, max, prev int) ([][]byte, error) {
	// Size the split from compressed bytes, as raw size over-splits. Aim below max to leave room
	// for a part that compresses worse than average.
	target := max * 3 / 4
	if target < 1 {
		target = 1 // a pathologically small cap must not divide by zero
	}
	if prev > 1 && len(metrics) > 1 {
		out, err := gzipSplit(metrics, prev, max)
		if err != nil {
			return nil, err
		}
		total := 0
		for _, p := range out {
			total += len(p)
		}
		if total/target+1 >= prev {
			return out, nil
		}
	}

	gz, err := gzipRecords(metrics)
	if err != nil {
		return nil, err
	}
	if len(gz) <= max {
		return [][]byte{gz}, nil
	}
	return gzipSplit(metrics, len(gz)/target+1, max)
}

func gzipSplit(metrics []store.TransportMetric, n, max int) ([][]byte, error) {
	var out [][]byte
	for _, part := range splitEvenly(metrics, n) {
		if err := appendGzipped(&out, part, max); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// appendGzipped gzips part, halving it until each piece fits in max. A single record too big
// is appended anyway, so the Put fails loudly.
func appendGzipped(out *[][]byte, part []store.TransportMetric, max int) error {
	if len(part) == 0 {
		return nil
	}
	gz, err := gzipRecords(part)
	if err != nil {
		return err
	}
	if len(gz) <= max || len(part) == 1 {
		*out = append(*out, gz)
		return nil
	}
	mid := len(part) / 2
	if err := appendGzipped(out, part[:mid], max); err != nil {
		return err
	}
	return appendGzipped(out, part[mid:], max)
}

func splitEvenly(metrics []store.TransportMetric, n int) [][]store.TransportMetric {
	if len(metrics) == 0 {
		return nil
	}
	if n < 1 {
		n = 1
	}
	if n > len(metrics) {
		n = len(metrics)
	}
	size := (len(metrics) + n - 1) / n
	out := make([][]store.TransportMetric, 0, n)
	for i := 0; i < len(metrics); i += size {
		end := min(i+size, len(metrics))
		out = append(out, metrics[i:end])
	}
	return out
}

func (m *MetricsCXOPublisher) recordError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastError = err
}

// LastError returns the publish loop's latest error, or nil if the last tick succeeded.
func (m *MetricsCXOPublisher) LastError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastError
}

// gzipRecords streams metrics one record at a time into gzip, matching gzip of json.Marshal
// ("[]" if empty), so the large JSON body is never held in the heap.
func gzipRecords(metrics []store.TransportMetric) ([]byte, error) {
	var buf bytes.Buffer
	// BestSpeed, because the body is rebuilt every tick and deflate dominated TPD's CPU. The
	// slightly larger output stays far below the split ceiling.
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write([]byte{'['}); err != nil {
		return nil, err
	}
	for i := range metrics {
		if i > 0 {
			if _, err := zw.Write([]byte{','}); err != nil {
				return nil, err
			}
		}
		b, err := fastJSON.Marshal(&metrics[i])
		if err != nil {
			return nil, err
		}
		if _, err := zw.Write(b); err != nil {
			return nil, err
		}
	}
	if _, err := zw.Write([]byte{']'}); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	// The body is held until its day settles; do not hold the growth slack too.
	out := buf.Bytes()
	if cap(out)-len(out) > len(out)/8 {
		out = bytes.Clone(out)
	}
	return out, nil
}

// Publisher returns the underlying feed publisher, for introspection.
func (x *MetricsCXOPublisher) Publisher() *treestore.Publisher { return x.pub }

// todayStore is the delta read of today's metrics, re-reading only changed transports. A
// store without it is read whole.
type todayStore interface {
	GetTodayTransportMetrics(ctx context.Context) ([]store.TransportMetric, error)
}

// leafStore keeps settled days' leaves across restarts
// (store.SaveMetricsLeaf / LoadMetricsLeaves).
type leafStore interface {
	SaveMetricsLeaf(ctx context.Context, date string, parts [][]byte) error
	LoadMetricsLeaves(ctx context.Context, dates []string) (map[string][][]byte, error)
}

// fetch reads the given number of most recent days.
func (m *MetricsCXOPublisher) fetch(ctx context.Context, days int) ([]store.TransportMetric, error) {
	if days == 1 {
		if ts, ok := m.api.store.(todayStore); ok {
			return ts.GetTodayTransportMetrics(ctx)
		}
	}
	return m.api.store.GetAllTransportMetrics(ctx, store.MetricsQuery{
		Days:      days,
		Live:      "all",
		Edges:     true,
		Bandwidth: true,
		Latency:   true,
	})
}

// loadSettled returns the saved leaves of the given settled dates.
func (m *MetricsCXOPublisher) loadSettled(ctx context.Context, dates []string) map[string][][]byte {
	ls, ok := m.api.store.(leafStore)
	if !ok || len(dates) == 0 {
		return map[string][][]byte{}
	}
	got, err := ls.LoadMetricsLeaves(ctx, dates)
	if err != nil {
		m.log.WithError(err).Debug("could not load saved metrics leaves; rebuilding the window")
		return map[string][][]byte{}
	}
	for date, parts := range got {
		if emptyLeaf(parts) {
			m.log.WithField("date", date).Warn("saved metrics day holds no transports; rebuilding it")
			delete(got, date)
		}
	}
	return got
}

// emptyLeaf reports whether a day's parts hold no transport or do not decode. No day is
// without traffic, so such a leaf came from a read that missed rows.
func emptyLeaf(parts [][]byte) bool {
	n, err := store.CountMetricRecords(parts)
	return err != nil || n == 0
}

// settle remembers the bodies of days still open and saves every day that
// has settled since it was last published. open is the dates still open now.
func (m *MetricsCXOPublisher) settle(ctx context.Context, bodies map[string][][]byte, open []string) {
	isOpen := make(map[string]bool, len(open))
	for _, d := range open {
		isOpen[d] = true
	}
	maps.Copy(m.unsaved, bodies)
	ls, ok := m.api.store.(leafStore)
	for date, parts := range m.unsaved {
		if isOpen[date] || !m.final[date] {
			continue
		}
		if emptyLeaf(parts) {
			// Not saved, so the next start rebuilds the day from its rows.
			m.log.WithField("date", date).Warn("settled metrics day holds no transports; not saving it")
			delete(m.unsaved, date)
			delete(m.final, date)
			continue
		}
		if ok {
			if err := ls.SaveMetricsLeaf(ctx, date, parts); err != nil {
				m.log.WithError(err).WithField("date", date).Debug("could not save settled metrics leaf")
				continue // try again next tick
			}
		}
		delete(m.unsaved, date)
		delete(m.final, date)
	}
}

// setParts records next as the part counts of the published days. Only the
// publish loop calls it.
func (m *MetricsCXOPublisher) setParts(next map[string]int) {
	m.parts = next
	dates := slices.Collect(maps.Keys(next))
	// The date format sorts lexically into chronological order.
	slices.Sort(dates)
	slices.Reverse(dates)
	m.mu.Lock()
	m.published = dates
	m.mu.Unlock()
}

// PublishedDays returns the dates of the day leaves on the feed, newest first.
func (m *MetricsCXOPublisher) PublishedDays() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.published)
}

// PublishedDayParts returns the parts of date's day leaf as the feed carries
// them, in path order, or false when the feed has none.
func (m *MetricsCXOPublisher) PublishedDayParts(date string) ([][]byte, bool) {
	var parts [][]byte
	m.pub.Walk(store.MetricsDayPath(date), func(_ string, value []byte) bool {
		parts = append(parts, value)
		return true
	})
	return parts, len(parts) > 0
}
