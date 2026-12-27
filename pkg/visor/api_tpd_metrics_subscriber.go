// Package visor pkg/visor/api_tpd_metrics_subscriber.go c3-vis-core
// Reads TPD's per-day CXO metrics leaves and joins them into one window, still accepting the
// old "metrics/days/<n>" layout from older TPDs.
package visor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/skycoin/skywire/pkg/cxo/cxosub"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
)

// ErrTPDMetricsNotReady means no snapshot exists for the window yet. Fall back to HTTP.
var ErrTPDMetricsNotReady = errors.New("tpd metrics: cxo cache miss")

// FetchTransportMetricsCXO returns the window as one JSON array of store.TransportMetric.
// Asking for more days than are published returns those that are.
func (v *Visor) FetchTransportMetricsCXO(days int) (body []byte, ts time.Time, err error) {
	err = v.transportMetricsRead(days, func(snap metricsSnapshot) (err error) {
		body, ts, err = readTransportMetricsCXO(snap, max(days, 1))
		return err
	})
	return body, ts, err
}

// transportMetricsReduced returns the window folded to one row per transport.
func (v *Visor) transportMetricsReduced(days, limit int, liveOnly bool) (out compactTransportMetrics, ts time.Time, err error) {
	err = v.transportMetricsRead(days, func(snap metricsSnapshot) (err error) {
		out, ts, err = reduceTransportMetricDays(snap, max(days, 1), limit, liveOnly)
		return err
	})
	return out, ts, err
}

// transportMetricsRead runs read on the newest days of the feed once they are synced.
func (v *Visor) transportMetricsRead(days int, read func(metricsSnapshot) error) error {
	mgr := v.CXOSubMgr()
	if mgr == nil {
		return ErrTPDMetricsNotReady
	}
	// Only the days asked for are fetched. The manager holds the feed for a few minutes after
	// the release, so a first sync that outlasts this call still completes.
	mgr.AcquireMetricsFor(TabMetrics, days)
	defer mgr.ReleaseFor(TabMetrics)

	// Wait a bounded time for the first fill and read nothing before it, or a part-filled
	// snapshot reads as a day with no traffic.
	if !mgr.WaitForFirstSync(context.Background(), FeedTPDMetrics, cxosub.FeedFirstSyncTimeout(FeedTPDMetrics)) {
		return ErrTPDMetricsNotReady
	}
	if metricsSnapshotStale(mgr, time.Now()) {
		return ErrTPDMetricsNotReady
	}
	return read(mgr)
}

// metricsSnapshotStale reports a snapshot with day leaves whose newest is
// older than yesterday (UTC). Its window would be served as today's.
func metricsSnapshotStale(mgr metricsSnapshot, now time.Time) bool {
	dates := transportMetricDates(mgr)
	if len(dates) == 0 {
		return false
	}
	yesterday := now.UTC().AddDate(0, 0, -1).Format(tpdstore.MetricsDateFormat)
	return dates[0] < yesterday
}

// metricsSnapshot is the part of CXOSubscriptionManager the assembly reads, so tests can use
// a map.
type metricsSnapshot interface {
	Get(feed CXOFeed, path string) ([]byte, time.Time, bool)
	SyncedAt(feed CXOFeed, path string) (time.Time, bool)
	Walk(feed CXOFeed, prefix string, fn func(path string, body []byte) bool) bool
}

func readTransportMetricsCXO(mgr metricsSnapshot, days int) ([]byte, time.Time, error) {
	if body, ts, err := assembleTransportMetricDays(mgr, days); err == nil {
		return body, ts, nil
	}
	// Fall back to the pre-day-leaf layout, which a TPD that has not
	// updated yet is still publishing.
	return fetchLegacyMetricsWindow(mgr, days)
}

// assembleTransportMetricDays joins the N newest day leaves to one record per transport. A
// one day window passes through unchanged.
func assembleTransportMetricDays(mgr metricsSnapshot, days int) ([]byte, time.Time, error) {
	dates := transportMetricDates(mgr)
	if len(dates) == 0 {
		return nil, time.Time{}, ErrTPDMetricsNotReady
	}
	if len(dates) > days {
		dates = dates[:days]
	}

	var newest time.Time
	perDay := make([][]tpdstore.TransportMetric, 0, len(dates))
	for _, date := range dates {
		body, ts, err := dayLeafBody(mgr, date)
		if err != nil {
			continue
		}
		if ts.After(newest) {
			newest = ts
		}
		if len(dates) == 1 {
			return body, ts, nil
		}
		var recs []tpdstore.TransportMetric
		if err := json.Unmarshal(body, &recs); err != nil {
			return nil, time.Time{}, fmt.Errorf("%w: day %s: %v", ErrTPDMetricsNotReady, date, err)
		}
		perDay = append(perDay, recs)
	}
	if len(perDay) == 0 {
		return nil, time.Time{}, ErrTPDMetricsNotReady
	}

	merged, err := json.Marshal(tpdstore.MergeDailyMetrics(perDay))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: %v", ErrTPDMetricsNotReady, err)
	}
	return merged, newest, nil
}

// transportMetricDates returns the dates with leaves, newest first, walking paths only so no
// body is gunzipped.
func transportMetricDates(mgr metricsSnapshot) []string {
	seen := make(map[string]struct{})
	mgr.Walk(FeedTPDMetrics, tpdstore.MetricsDayPrefix, func(p string, _ []byte) bool {
		if date, ok := tpdstore.MetricsDayDate(p); ok {
			seen[date] = struct{}{}
		}
		return true
	})
	if len(seen) == 0 {
		return nil
	}
	dates := make([]string, 0, len(seen))
	for d := range seen {
		dates = append(dates, d)
	}
	// The date format sorts lexically into chronological order.
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	return dates
}

// dayLeafBody returns one day's decoded (gunzipped) JSON array,
// stitching the part leaves back together if the day was split.
func dayLeafBody(mgr metricsSnapshot, date string) ([]byte, time.Time, error) {
	return joinTransportMetricParts(dayLeafParts(mgr, date))
}

// dayLeafParts returns one day's bodies as published, in publication order.
func dayLeafParts(mgr metricsSnapshot, date string) ([][]byte, time.Time) {
	base := tpdstore.MetricsDayPath(date)
	if body, ts, ok := mgr.Get(FeedTPDMetrics, base); ok && len(body) > 0 {
		return [][]byte{body}, ts
	}
	return transportMetricParts(mgr, base)
}

// fetchLegacyMetricsWindow reads the one-leaf-per-window layout a TPD
// that predates the day leaves still publishes.
func fetchLegacyMetricsWindow(mgr metricsSnapshot, days int) ([]byte, time.Time, error) {
	path := fmt.Sprintf("metrics/days/%d", days)
	if body, ts, ok := mgr.Get(FeedTPDMetrics, path); ok && len(body) > 0 {
		return cxoutils.Gunzip(body), ts, nil
	}
	return joinTransportMetricParts(transportMetricParts(mgr, path))
}

// transportMetricParts returns the part bodies under base, in publication order. They are
// shared, never changed in place, and decoded after Walk let go of the feed's lock.
func transportMetricParts(mgr metricsSnapshot, base string) ([][]byte, time.Time) {
	type part struct {
		path string
		body []byte
	}
	var parts []part
	var newest time.Time

	mgr.Walk(FeedTPDMetrics, base+"/part/", func(p string, body []byte) bool {
		if len(body) > 0 {
			parts = append(parts, part{path: p, body: body})
		}
		return true
	})
	// Walk iterates a map, so order is arbitrary; the zero-padded part index
	// makes a lexical sort the publication order.
	slices.SortFunc(parts, func(a, b part) int {
		return cmp.Compare(a.path, b.path)
	})
	bodies := make([][]byte, len(parts))
	for i, p := range parts {
		bodies[i] = p.body
		if ts, ok := mgr.SyncedAt(FeedTPDMetrics, p.path); ok && ts.After(newest) {
			newest = ts
		}
	}
	return bodies, newest
}

// joinTransportMetricParts gunzips part bodies and splices them into one array without
// decoding, as they are disjoint and large.
func joinTransportMetricParts(parts [][]byte, newest time.Time) ([]byte, time.Time, error) {
	if len(parts) == 0 {
		return nil, time.Time{}, ErrTPDMetricsNotReady
	}
	bodies := make([][]byte, len(parts))
	for i, p := range parts {
		// Gunzip passes raw bodies through, so this reads gzipped and older uncompressed ones.
		bodies[i] = cxoutils.Gunzip(p)
	}
	if len(bodies) == 1 {
		return bodies[0], newest, nil
	}
	joined, err := spliceJSONArrays(bodies)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: %v", ErrTPDMetricsNotReady, err)
	}
	return joined, newest, nil
}

// spliceJSONArrays concatenates JSON arrays at byte level and errors on a non-array body.
func spliceJSONArrays(bodies [][]byte) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	first := true
	for i, body := range bodies {
		inner := bytes.TrimSpace(body)
		if len(inner) < 2 || inner[0] != '[' || inner[len(inner)-1] != ']' {
			return nil, fmt.Errorf("part %d is not a JSON array", i)
		}
		if inner = bytes.TrimSpace(inner[1 : len(inner)-1]); len(inner) == 0 {
			continue
		}
		if !first {
			buf.WriteByte(',')
		}
		buf.Write(inner)
		first = false
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}
