// Package store pkg/deployment/tpd/store/cxo_metrics_layout.go c3-net-discovery
//
// CXO metrics feed layout, one leaf per UTC day so settled days never change. Live and
// Latency are only in the newest leaf, so a transport not in it reads back not live.
package store

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// MetricsDayPrefix is the sub-tree the per-day leaves live under. It
// is also what a subscriber's path prefix must cover.
const MetricsDayPrefix = "metrics/day/"

// MetricsDateFormat is the date layout of a day leaf path. It matches the one in
// the bw:daily:<id>:<date> redis keys.
const MetricsDateFormat = "2006-01-02"

// MetricsDayPath returns the leaf path for a day. Dates in this format sort by time, so a
// reader can find the N newest days with a string sort.
func MetricsDayPath(date string) string { return MetricsDayPrefix + date }

// MetricsDayPartPath returns the path of one part of a day leaf too big for one CXO object.
// It is zero-padded so a lexical sort gives publication order.
func MetricsDayPartPath(date string, part int) string {
	return fmt.Sprintf("%s/part/%04d", MetricsDayPath(date), part)
}

// MetricsDayDate extracts the date from a day-leaf or part path. It returns false outside
// MetricsDayPrefix, including legacy metrics/days/<n> leaves, which are not days.
func MetricsDayDate(path string) (string, bool) {
	if !strings.HasPrefix(path, MetricsDayPrefix) {
		return "", false
	}
	rest := path[len(MetricsDayPrefix):]
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" {
		return "", false
	}
	return rest, true
}

// MetricsWindowDates returns the dates of a days-long window ending at now, newest first.
// It must step like buildTransportMetrics so every row finds its date.
func MetricsWindowDates(now time.Time, days int) []string {
	if days < 1 {
		days = 1
	}
	now = now.UTC()
	out := make([]string, 0, days)
	for d := 0; d < days; d++ {
		out = append(out, now.AddDate(0, 0, -d).Format(MetricsDateFormat))
	}
	return out
}

// PivotDailyMetrics splits metrics into a slice per date, empty ones included. Only dates[0]
// has Live and Latency, and every transport with latency. Ones with neither are left out.
func PivotDailyMetrics(metrics []TransportMetric, dates []string) map[string][]TransportMetric {
	byDate := make(map[string][]TransportMetric, len(dates))
	for _, d := range dates {
		byDate[d] = []TransportMetric{}
	}
	if len(dates) == 0 {
		return byDate
	}
	current := dates[0]

	for i := range metrics {
		m := &metrics[i]
		var currentRows []DailyEdgeBandwidth
		for _, row := range m.Daily {
			if row.Date == current {
				currentRows = append(currentRows, row)
				continue
			}
			if _, inWindow := byDate[row.Date]; !inWindow {
				continue
			}
			byDate[row.Date] = append(byDate[row.Date], TransportMetric{
				ID:    m.ID,
				Type:  m.Type,
				Edges: m.Edges,
				Daily: []DailyEdgeBandwidth{row},
			})
		}
		if m.Latency == nil && len(currentRows) == 0 {
			continue
		}
		if currentRows == nil {
			currentRows = []DailyEdgeBandwidth{}
		}
		byDate[current] = append(byDate[current], TransportMetric{
			ID:      m.ID,
			Type:    m.Type,
			Live:    m.Live,
			Edges:   m.Edges,
			Latency: m.Latency,
			Daily:   currentRows,
		})
	}

	// Sort so an unchanged leaf encodes to the same bytes and is not sent again, whatever order
	// redis returned the transports in.
	for d := range byDate {
		sortMetricsByID(byDate[d])
	}
	return byDate
}

// MergeDailyMetrics joins day slices given newest first by transport ID. The newest mention
// sets Live, Latency, Type and Edges, and the result is sorted by ID to be deterministic.
func MergeDailyMetrics(days [][]TransportMetric) []TransportMetric {
	idx := make(map[string]int)
	out := make([]TransportMetric, 0)
	for _, day := range days {
		for i := range day {
			src := &day[i]
			j, seen := idx[src.ID]
			if !seen {
				out = append(out, TransportMetric{
					ID:      src.ID,
					Type:    src.Type,
					Live:    src.Live,
					Edges:   src.Edges,
					Latency: src.Latency,
					Daily:   append([]DailyEdgeBandwidth{}, src.Daily...),
				})
				idx[src.ID] = len(out) - 1
				continue
			}
			out[j].Daily = append(out[j].Daily, src.Daily...)
			// Fill from a later day only if the newest had none, which also makes mixed old and new
			// bodies safe.
			if out[j].Type == "" {
				out[j].Type = src.Type
			}
			if len(out[j].Edges) == 0 {
				out[j].Edges = src.Edges
			}
			if out[j].Latency == nil {
				out[j].Latency = src.Latency
			}
		}
	}
	sortMetricsByID(out)
	return out
}

func sortMetricsByID(m []TransportMetric) {
	slices.SortFunc(m, func(a, b TransportMetric) int {
		return cmp.Compare(a.ID, b.ID)
	})
}

// MetricsLateWindow is how long after UTC midnight yesterday stays open for late bandwidth
// reports.
const MetricsLateWindow = 15 * time.Minute

// OpenMetricsDays is how many of the newest days can still change at now. Older days are
// final, so a publisher computes them once and never reads them again.
func OpenMetricsDays(now time.Time) int {
	now = now.UTC()
	if now.Sub(now.Truncate(24*time.Hour)) < MetricsLateWindow {
		return 2
	}
	return 1
}

// PivotDay is one date's slice of PivotDailyMetrics, where current is dates[0]. A caller can
// encode one day at a time instead of holding every day's records.
func PivotDay(metrics []TransportMetric, date, current string) []TransportMetric {
	out := []TransportMetric{}
	for i := range metrics {
		m := &metrics[i]
		if date != current {
			for _, row := range m.Daily {
				if row.Date == date {
					out = append(out, TransportMetric{
						ID:    m.ID,
						Type:  m.Type,
						Edges: m.Edges,
						Daily: []DailyEdgeBandwidth{row},
					})
				}
			}
			continue
		}
		var currentRows []DailyEdgeBandwidth
		for _, row := range m.Daily {
			if row.Date == current {
				currentRows = append(currentRows, row)
			}
		}
		if m.Latency == nil && len(currentRows) == 0 {
			continue
		}
		if currentRows == nil {
			currentRows = []DailyEdgeBandwidth{}
		}
		out = append(out, TransportMetric{
			ID:      m.ID,
			Type:    m.Type,
			Live:    m.Live,
			Edges:   m.Edges,
			Latency: m.Latency,
			Daily:   currentRows,
		})
	}
	sortMetricsByID(out)
	return out
}
