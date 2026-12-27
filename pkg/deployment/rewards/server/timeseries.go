// Package rewardsserver pkg/deployment/rewards/server/timeseries.go c3-app-rewards
package rewardsserver

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/deployment"
	tpdapi "github.com/skycoin/skywire/pkg/deployment/tpd/api"
)

// TPD's small daily aggregate for the /stats charts, from CXO stats/daily with HTTP
// /metric as fallback (#4538). The page says which answered.

// tpdDailyByType is one transport type's contribution on one day.
type tpdDailyByType struct {
	Bandwidth uint64  `json:"bandwidth"`
	Latency   float64 `json:"latency"`
}

// tpdDailyPoint is one day of the network-wide aggregate.
type tpdDailyPoint struct {
	Date      string                    `json:"date"`
	Bandwidth uint64                    `json:"bandwidth"`
	Latency   float64                   `json:"latency"`
	ByType    map[string]tpdDailyByType `json:"by_type"`
}

// tpdDailyAggregate is the parsed aggregate with OK/Err, so a failed fetch never renders
// as zero.
type tpdDailyAggregate struct {
	Daily []tpdDailyPoint `json:"daily"`
	// Cumulative is TPD's running total, kept for the summary line.
	Cumulative struct {
		Bandwidth uint64                    `json:"bandwidth"`
		ByType    map[string]tpdDailyByType `json:"by_type"`
	} `json:"cumulative"`
	Fetched string `json:"fetched"`
	// Source says whether these came from CXO stats/daily or HTTP /metric, shown on the page.
	Source string `json:"source,omitempty"`
}

const (
	tpdDailyCacheFile = "tpd_daily.json"
	// tpdDailyDays is the window requested. TPD may hold less, and pages do not pad it.
	tpdDailyDays = 30
)

// fetchTPDDailyAggregate tries CXO, then disk cache, then HTTP. CXO comes first because
// it is already local and fresher than the cache.
func fetchTPDDailyAggregate() (*tpdDailyAggregate, error) {
	daily, src, cxoErr := cxoDailyStats()
	if cxoErr == nil {
		agg := dailyAggregateFromCXO(daily)
		agg.Source = src.String()
		return agg, nil
	}

	cachePath := filepath.Join(tempStatsPath, tpdDailyCacheFile)
	if info, err := os.Stat(cachePath); err == nil && time.Since(info.ModTime()) <= tpdSummaryCacheMaxAge {
		if data, rErr := os.ReadFile(cachePath); rErr == nil { //nolint:gosec
			var agg tpdDailyAggregate
			if json.Unmarshal(data, &agg) == nil && len(agg.Daily) > 0 {
				// Say that this is the page cache, not a fetch.
				agg.Source = cachedSourceLabel(statsAgeString(time.Since(info.ModTime())), agg.Source)
				return &agg, nil
			}
		}
	}

	tpdURL := strings.TrimSuffix(deployment.Prod.TransportDiscovery, "/")
	url := fmt.Sprintf("%s/metric?days=%d", tpdURL, tpdDailyDays)

	resp, err := statsHTTPGet(url)
	if err != nil {
		return nil, fmt.Errorf("TPD request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TPD returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read TPD response: %w", err)
	}

	var agg tpdDailyAggregate
	if err := json.Unmarshal(body, &agg); err != nil {
		return nil, fmt.Errorf("failed to parse TPD daily aggregate: %w", err)
	}
	if len(agg.Daily) == 0 {
		return nil, fmt.Errorf("TPD daily aggregate carried no days")
	}
	// TPD returns newest-first; charts read left-to-right oldest-first.
	slices.SortFunc(agg.Daily, func(a, b tpdDailyPoint) int {
		return cmp.Compare(a.Date, b.Date)
	})
	agg.Fetched = time.Now().UTC().Format(time.RFC3339)
	agg.Source = httpStatsSource("/metric", cxoErr.Error()).String()

	if data, mErr := json.Marshal(&agg); mErr == nil {
		os.WriteFile(cachePath, data, 0600) //nolint:errcheck,gosec
	}
	return &agg, nil
}

// dailyAggregateFromCXO converts stats/daily to the chart shape, the same numbers as GET
// /metric without recomputation.
func dailyAggregateFromCXO(d *tpdapi.DailyStats) *tpdDailyAggregate {
	agg := &tpdDailyAggregate{
		Daily:   make([]tpdDailyPoint, 0, len(d.Daily)),
		Fetched: d.ObservedAt.UTC().Format(time.RFC3339),
	}
	for _, day := range d.Daily {
		p := tpdDailyPoint{
			Date:      day.Date,
			Bandwidth: day.Bandwidth,
			Latency:   day.Latency,
			ByType:    make(map[string]tpdDailyByType, len(day.ByType)),
		}
		for t, v := range day.ByType {
			if v == nil {
				continue
			}
			p.ByType[t] = tpdDailyByType{Bandwidth: v.Bandwidth, Latency: v.Latency}
		}
		agg.Daily = append(agg.Daily, p)
	}
	// The feed publishes newest-first, as the endpoint does; charts read
	// left-to-right oldest-first.
	slices.SortFunc(agg.Daily, func(a, b tpdDailyPoint) int {
		return cmp.Compare(a.Date, b.Date)
	})

	if d.Cumulative != nil {
		agg.Cumulative.Bandwidth = d.Cumulative.Bandwidth
		agg.Cumulative.ByType = make(map[string]tpdDailyByType, len(d.Cumulative.ByType))
		for t, v := range d.Cumulative.ByType {
			if v == nil {
				continue
			}
			agg.Cumulative.ByType[t] = tpdDailyByType{Bandwidth: v.Bandwidth, Latency: v.Latency}
		}
	}
	return agg
}

// tpdAggregateCaveat notes these are TPD's own aggregates, not the min()-verified reward
// figures (see fillTPDBandwidth).
const tpdAggregateCaveat = "Transport Discovery's own daily aggregate. " +
	"These are TPD's reported totals, <b>not</b> the min()-verified per-edge figures used by the " +
	"reward calculation — a transport whose two edges disagree is counted here as reported. " +
	"Correct as a trend; do not read these as reward-verified bandwidth."

// aggregateProvenance renders the caveat plus whether CXO or HTTP delivered the numbers.
func aggregateProvenance(agg *tpdDailyAggregate) string {
	out := fmt.Sprintf("<p style='color:#888;font-size:11px;'>%s</p>", tpdAggregateCaveat)
	if agg != nil && agg.Source != "" {
		out += fmt.Sprintf("<p style='color:#888;font-size:11px;'>%s</p>", html.EscapeString(agg.Source))
	}
	return out
}

// transportTypeSeries builds a series per type in stable order. missingIsGap gives NaN
// for unmeasured days (latency), else zero (bandwidth).
func transportTypeSeries(daily []tpdDailyPoint, missingIsGap bool, pick func(tpdDailyByType) float64) []chartSeries {
	totals := make(map[string]float64)
	for _, d := range daily {
		for t, v := range d.ByType {
			totals[t] += pick(v)
		}
	}
	types := sortedMapKeys(totals)

	series := make([]chartSeries, 0, len(types))
	for i, t := range types {
		vals := make([]float64, len(daily))
		for di, d := range daily {
			rec, ok := d.ByType[t]
			switch {
			case ok:
				vals[di] = pick(rec)
			case missingIsGap:
				vals[di] = math.NaN()
			default:
				vals[di] = 0
			}
		}
		series = append(series, chartSeries{
			Name:  t,
			Color: chartColors[i%len(chartColors)],
			Vals:  vals,
		})
	}
	return series
}

// renderBandwidthTimeSeries renders daily total bandwidth as a stacked area by
// transport type. On a fetch failure it says so; it never draws a zero series.
func renderBandwidthTimeSeries(agg *tpdDailyAggregate, err error) string {
	if err != nil {
		return fmt.Sprintf("<h3>Bandwidth Over Time</h3><p style='color:#FF6384;'>Bandwidth time series unavailable: %s</p>",
			html.EscapeString(err.Error()))
	}
	daily := agg.Daily
	labels := shortDates(datesOf(daily))
	series := transportTypeSeries(daily, false, func(v tpdDailyByType) float64 { return float64(v.Bandwidth) })
	for i := range series {
		var tot uint64
		for _, d := range daily {
			tot += d.ByType[series[i].Name].Bandwidth
		}
		series[i].Note = formatBytesChart(tot) + " over the window"
	}

	opts := chartOpts{
		Width: 900, Height: 280, Labels: labels,
		Title:      fmt.Sprintf("Bandwidth Over Time (%d days reported)", len(daily)),
		YAxisLabel: "daily bytes across all transports, stacked by transport type",
		FormatY:    func(v float64) string { return formatBytesChart(uint64(v)) },
	}
	out := renderStackedAreaSVG(opts, series)
	out += aggregateProvenance(agg)
	out += renderDailyTable(daily, "Bandwidth", func(d tpdDailyPoint) string {
		return formatBytesChart(d.Bandwidth)
	})
	return out
}

// renderLatencyTimeSeries draws daily latency per type as separate lines, since stacking
// averages is meaningless.
func renderLatencyTimeSeries(agg *tpdDailyAggregate, err error) string {
	if err != nil {
		return fmt.Sprintf("<h3>Latency Over Time</h3><p style='color:#FF6384;'>Latency time series unavailable: %s</p>",
			html.EscapeString(err.Error()))
	}
	daily := agg.Daily
	labels := shortDates(datesOf(daily))

	series := []chartSeries{{
		Name:  "all transports",
		Color: "#FFFFFF",
		Vals:  make([]float64, len(daily)),
	}}
	for i, d := range daily {
		series[0].Vals[i] = d.Latency
	}
	byType := transportTypeSeries(daily, true, func(v tpdDailyByType) float64 { return v.Latency })
	series = append(series, byType...)

	// One readout per day covering every line, so hovering a column reports the
	// whole cross-section without an element per pixel.
	hover := make([]string, len(daily))
	for i, d := range daily {
		parts := []string{fmt.Sprintf("%s — all: %.0f ms", d.Date, d.Latency)}
		for _, t := range sortedMapKeys(latencyOf(d)) {
			parts = append(parts, fmt.Sprintf("%s: %.0f ms", t, d.ByType[t].Latency))
		}
		hover[i] = strings.Join(parts, "\n")
	}

	opts := chartOpts{
		Width: 900, Height: 260, Labels: labels,
		Title:      fmt.Sprintf("Latency Over Time (%d days reported)", len(daily)),
		YAxisLabel: "average transport latency, milliseconds",
		FormatY:    func(v float64) string { return fmt.Sprintf("%.0f ms", v) },
	}
	out := renderLineSVG(opts, series, hover)
	out += aggregateProvenance(agg)
	out += renderDailyTable(daily, "Avg latency", func(d tpdDailyPoint) string {
		return fmt.Sprintf("%.1f ms", d.Latency)
	})
	return out
}

// latencyOf returns a day's per-type latency map for stable ordering.
func latencyOf(d tpdDailyPoint) map[string]float64 {
	m := make(map[string]float64, len(d.ByType))
	for t, v := range d.ByType {
		m[t] = v.Latency
	}
	return m
}

func datesOf(daily []tpdDailyPoint) []string {
	out := make([]string, len(daily))
	for i, d := range daily {
		out[i] = d.Date
	}
	return out
}

// renderDailyTable prints the same series as text under the chart — the pages
// are terminal-themed and the numbers are worth reading directly.
func renderDailyTable(daily []tpdDailyPoint, header string, cell func(tpdDailyPoint) string) string {
	var sb strings.Builder
	sb.WriteString("<details style='margin:8px 0;'><summary style='cursor:pointer;color:#3399FF;'>daily values</summary><pre>")
	fmt.Fprintf(&sb, "%-12s %s\n", "Date", header)
	for _, d := range slices.Backward(daily) {
		fmt.Fprintf(&sb, "%-12s %s\n", d.Date, cell(d))
	}
	sb.WriteString("</pre></details>")
	return sb.String()
}
