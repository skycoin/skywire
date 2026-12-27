// Package rewardsserver pkg/deployment/rewards/server/visorbandwidth.go c3-app-rewards
package rewardsserver

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/skycoin/skywire/deployment"
	tpdapi "github.com/skycoin/skywire/pkg/deployment/tpd/api"
	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
)

// Per-visor bandwidth history, summed locally from the CXO metrics feed (#4538). Visors
// are picked by transport count, not bandwidth, and the page says so.

const (
	visorBWCacheFile = "tpd_visor_bw.json"
	// visorBWCacheMaxAge is long because this costs two TPD round trips and daily totals
	// barely move.
	visorBWCacheMaxAge = 15 * time.Minute
	// visorBWTopN is how many visors get their own band. Each adds ~1.6 KB to
	// the TPD request and one path to the chart.
	visorBWTopN = 20
)

// visorBWPoint is one visor's bandwidth on one day.
type visorBWPoint struct {
	Date  string `json:"date"`
	Total uint64 `json:"total"`
}

// visorBWEntry is one visor's series plus the transport count it was selected
// on.
type visorBWEntry struct {
	PK         string         `json:"pk"`
	Transports int            `json:"transports"`
	Daily      []visorBWPoint `json:"daily"`
	Total      uint64         `json:"total"`
	// Reported is false when TPD had no record for any day. Such visors are listed but not
	// charted, as "0 B" would read as measured.
	Reported bool `json:"reported"`
}

// visorBandwidthData is the cached page payload. A failed bandwidth fetch still shows the
// ranking, not zeroes.
type visorBandwidthData struct {
	Dates       []string       `json:"dates"`
	Visors      []visorBWEntry `json:"visors"`
	TotalVisors int            `json:"total_visors"`
	BandwidthOK bool           `json:"bandwidth_ok"`
	BandwidthE  string         `json:"bandwidth_err,omitempty"`
	LastUpdated string         `json:"last_updated"`
	// BandwidthSrc and RankSrc name each half's source, as their freshness can differ.
	BandwidthSrc string `json:"bandwidth_src,omitempty"`
	RankSrc      string `json:"rank_src,omitempty"`
}

// fetchVisorBandwidth builds the per-visor series, cached on disk.
func fetchVisorBandwidth() (*visorBandwidthData, error) {
	cachePath := filepath.Join(tempStatsPath, visorBWCacheFile)
	if info, err := os.Stat(cachePath); err == nil && time.Since(info.ModTime()) <= visorBWCacheMaxAge {
		if data, rErr := os.ReadFile(cachePath); rErr == nil { //nolint:gosec
			var d visorBandwidthData
			if json.Unmarshal(data, &d) == nil && len(d.Visors) > 0 {
				// Label cached data as cached, so the stored sources do not read as current.
				age := statsAgeString(time.Since(info.ModTime()))
				d.RankSrc = cachedSourceLabel(age, d.RankSrc)
				d.BandwidthSrc = cachedSourceLabel(age, d.BandwidthSrc)
				return &d, nil
			}
		}
	}

	tpdURL := strings.TrimSuffix(deployment.Prod.TransportDiscovery, "/")

	// The metrics digest serves both halves of this page: the bandwidth
	// series, and — only if the per-key index fetch fails — the ranking too.
	var daily *visorDays
	var edges map[string]int
	var metricsSrc statsSource
	metricsErr := errors.New("metrics digest not built yet")
	switch d := currentMetricsDigest(); {
	case d == nil:
	case d.winErr != "":
		metricsErr = errors.New(d.winErr)
	default:
		daily, edges, metricsSrc, metricsErr = d.daily, d.edges, d.src, nil
	}

	counts, rankSrc, err := visorTransportCounts(tpdURL, edges)
	if err != nil {
		return nil, err
	}

	ranked := sortedMapKeys(counts)
	if len(ranked) > visorBWTopN {
		ranked = ranked[:visorBWTopN]
	}

	out := &visorBandwidthData{
		TotalVisors: len(counts),
		LastUpdated: time.Now().UTC().Format(time.RFC3339),
		RankSrc:     rankSrc.String(),
	}
	for _, pk := range ranked {
		out.Visors = append(out.Visors, visorBWEntry{PK: pk, Transports: counts[pk]})
	}

	cxoMiss := "not attempted"
	if metricsErr != nil {
		cxoMiss = metricsErr.Error()
	} else if bwErr := fillVisorBandwidthFromDaily(out, daily); bwErr != nil {
		cxoMiss = bwErr.Error()
	} else {
		out.BandwidthSrc = metricsSrc.String()
	}
	// The per-visor HTTP query is a last resort, when the local derivation gave nothing.
	if !out.BandwidthOK {
		if bwErr := fillVisorBandwidth(tpdURL, out); bwErr != nil {
			out.BandwidthE = bwErr.Error()
		} else {
			out.BandwidthSrc = httpStatsSource("/metric/visor/{pks}", cxoMiss).String()
		}
	}

	if data, mErr := json.Marshal(out); mErr == nil {
		os.WriteFile(cachePath, data, 0600) //nolint:errcheck,gosec
	}
	return out, nil
}

// visorTransportCounts tries HTTP first, as only per-key-stats counts registered
// transports. The fallback from metrics edges misses some and is labeled.
func visorTransportCounts(tpdURL string, edges map[string]int) (map[string]int, statsSource, error) {
	counts, err := fetchPerKeyTransportCounts(tpdURL)
	if err == nil && len(counts) > 0 {
		return counts, statsSource{Via: "HTTP over dmsg", Path: "/all-transports/per-key-stats"}, nil
	}
	why := "carried no visors"
	if err != nil {
		why = err.Error()
	}
	if edges == nil {
		return nil, statsSource{}, fmt.Errorf("TPD per-key stats unavailable (%s) and the CXO metrics feed is cold", why)
	}
	if len(edges) == 0 {
		return nil, statsSource{}, fmt.Errorf("TPD per-key stats unavailable (%s) and the CXO metrics feed named no edges", why)
	}
	return edges, statsSource{
		Via:  "CXO",
		Path: tpdstore.MetricsDayPrefix + "* (edges)",
		Note: "per-key index unavailable (" + why + "); counts are transports SEEN IN THE METRICS WINDOW, not registered transports",
	}, nil
}

// fillVisorBandwidthFromMetrics sums daily bytes per visor, edge A being Edges[0].
// Rows with only combined `bandwidth` split evenly, and expire at 35 days.
func fillVisorBandwidthFromMetrics(out *visorBandwidthData, metrics []tpdstore.TransportMetric) error {
	return fillVisorBandwidthFromDaily(out, visorDailyFromMetrics(metrics))
}

// fillVisorBandwidthFromDaily fills the selected visors' series from daily.
func fillVisorBandwidthFromDaily(out *visorBandwidthData, daily *visorDays) error {
	byPK := make(map[string]map[string]uint64, len(out.Visors))
	for _, v := range out.Visors {
		if days := daily.of(v.PK); len(days) > 0 {
			byPK[v.PK] = days
		}
	}

	// Report only measured days, since a padded zero would claim the network moved nothing.
	reported := make(map[string]struct{})
	for _, days := range byPK {
		for date := range days {
			reported[date] = struct{}{}
		}
	}
	if len(reported) == 0 {
		return fmt.Errorf("the CXO metrics window carries no bandwidth for the selected visors")
	}
	dates := make([]string, 0, len(reported))
	for d := range reported {
		dates = append(dates, d)
	}
	slices.Sort(dates)
	out.Dates = dates

	for i := range out.Visors {
		days := byPK[out.Visors[i].PK]
		out.Visors[i].Daily = nil
		out.Visors[i].Total = 0
		out.Visors[i].Reported = len(days) > 0
		for _, d := range dates {
			out.Visors[i].Daily = append(out.Visors[i].Daily, visorBWPoint{Date: d, Total: days[d]})
			out.Visors[i].Total += days[d]
		}
	}
	out.BandwidthOK = true
	return nil
}

// fetchPerKeyTransportCounts reads the cheap per-visor transport index.
func fetchPerKeyTransportCounts(tpdURL string) (map[string]int, error) {
	counts, _, err := fetchPerKeyTransportCountsSnapshot(tpdURL)
	return counts, err
}

// fetchPerKeyTransportCountsSnapshot also returns the body's own snapshot total (0 if
// absent), the only fair check as the total moves fast (#4513).
func fetchPerKeyTransportCountsSnapshot(tpdURL string) (map[string]int, int, error) {
	resp, err := statsHTTPGet(tpdURL + "/all-transports/per-key-stats")
	if err != nil {
		return nil, 0, fmt.Errorf("TPD per-key request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("TPD returned status %d for per-key stats", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to read TPD per-key stats: %w", err)
	}
	// An OBJECT keyed by public key, not an array — each value is that visor's
	// transport counts, with "total" alongside the per-type entries.
	var raw map[string]map[string]int
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, fmt.Errorf("failed to parse TPD per-key stats: %w", err)
	}
	counts := make(map[string]int, len(raw))
	for pk, byType := range raw {
		counts[pk] = byType["total"]
	}
	// An absent or unparseable stamp is zero, which the gate reads as "this
	// body cannot be checked against itself" — the same as an older TPD.
	snapTotal, sErr := strconv.Atoi(resp.Header.Get(tpdapi.SnapshotTransportsHeader))
	if sErr != nil {
		snapTotal = 0
	}
	return counts, snapTotal, nil
}

// fillVisorBandwidth fetches the selected visors' daily series in one request. It is best
// effort, and failure keeps the ranking and is reported.
func fillVisorBandwidth(tpdURL string, out *visorBandwidthData) error {
	pks := make([]string, 0, len(out.Visors))
	for _, v := range out.Visors {
		pks = append(pks, v.PK)
	}
	url := fmt.Sprintf("%s/metric/visor/%s?days=%d", tpdURL, strings.Join(pks, ","), tpdDailyDays)

	resp, err := statsHTTPGet(url)
	if err != nil {
		return fmt.Errorf("TPD per-visor metric request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("TPD returned status %d for per-visor metrics", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read TPD per-visor metrics: %w", err)
	}

	var raw map[string]struct {
		Daily []struct {
			Date      string `json:"date"`
			Bandwidth *struct {
				Total uint64 `json:"total"`
			} `json:"bandwidth,omitempty"`
		} `json:"daily"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return fmt.Errorf("failed to parse TPD per-visor metrics: %w", err)
	}

	// TPD pads the window with dates that have no bandwidth, so trim to reported days rather
	// than chart zeroes.
	reported := make(map[string]struct{})
	for _, v := range raw {
		for _, d := range v.Daily {
			if d.Bandwidth != nil {
				reported[d.Date] = struct{}{}
			}
		}
	}
	if len(reported) == 0 {
		return fmt.Errorf("TPD reported no per-visor bandwidth over the last %d days", tpdDailyDays)
	}
	dates := make([]string, 0, len(reported))
	for d := range reported {
		dates = append(dates, d)
	}
	slices.Sort(dates)
	out.Dates = dates

	for i := range out.Visors {
		series, ok := raw[out.Visors[i].PK]
		if !ok {
			continue
		}
		byDate := make(map[string]uint64, len(series.Daily))
		for _, d := range series.Daily {
			if d.Bandwidth != nil {
				byDate[d.Date] = d.Bandwidth.Total
				out.Visors[i].Reported = true
			}
		}
		for _, d := range dates {
			out.Visors[i].Daily = append(out.Visors[i].Daily, visorBWPoint{Date: d, Total: byDate[d]})
			out.Visors[i].Total += byDate[d]
		}
	}
	out.BandwidthOK = true
	return nil
}

// renderVisorBandwidthHTML fetches and renders the per-visor page body.
func renderVisorBandwidthHTML() string {
	data, err := fetchVisorBandwidth()
	if err != nil {
		return fmt.Sprintf("<p style='color:#FF6384;'>Per-visor bandwidth unavailable: %s</p>",
			html.EscapeString(err.Error()))
	}
	return renderVisorBandwidthBody(data)
}

// renderVisorBandwidthBody renders an already-fetched payload.
func renderVisorBandwidthBody(data *visorBandwidthData) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<p>The %d most-connected visors of %d registered with Transport Discovery, "+
		"ranked by transport count, with their measured daily bandwidth.</p>", len(data.Visors), data.TotalVisors)
	sb.WriteString("<p style='color:#888;font-size:11px;'>TPD publishes no bandwidth-ranked visor index, " +
		"and ranking the whole network by bandwidth would mean a per-visor query for every registered key. " +
		"The selection here is therefore by <b>transport count</b> — these are the best-connected visors, " +
		"not necessarily the highest-bandwidth ones. Bandwidth figures are TPD's own reported totals, " +
		"not the min()-verified figures used by the reward calculation.</p>")
	sb.WriteString(renderVisorBandwidthSources(data))

	if !data.BandwidthOK {
		fmt.Fprintf(&sb, "<p style='color:#FF6384;'>Bandwidth series unavailable: %s — the transport-count ranking below is still current.</p>",
			html.EscapeString(data.BandwidthE))
		sb.WriteString(renderVisorRankTable(data, false))
		fmt.Fprintf(&sb, "<p style='color:#888;font-size:0.8em;'>Last updated: %s</p>", html.EscapeString(data.LastUpdated))
		return sb.String()
	}

	// Order bands by measured bandwidth so the chart reads largest-first.
	visors := make([]visorBWEntry, len(data.Visors))
	copy(visors, data.Visors)
	slices.SortFunc(visors, func(a, b visorBWEntry) int {
		return cmp.Or(
			cmp.Compare(b.Total, a.Total),
			cmp.Compare(a.PK, b.PK),
		)
	})

	series := make([]chartSeries, 0, len(visors))
	unreported := 0
	for _, v := range visors {
		if !v.Reported {
			unreported++
			continue
		}
		vals := make([]float64, len(data.Dates))
		for di, p := range v.Daily {
			if di < len(vals) {
				vals[di] = float64(p.Total)
			}
		}
		series = append(series, chartSeries{
			// Public keys are never truncated here; the legend wraps instead.
			Name:  v.PK,
			Color: chartColors[len(series)%len(chartColors)],
			Vals:  vals,
			Note:  formatBytesChart(v.Total) + " over the window",
		})
	}
	if len(series) == 0 {
		sb.WriteString("<p style='color:#FFCE56;'>None of the selected visors has reported bandwidth to Transport Discovery over this window.</p>")
		sb.WriteString(renderVisorRankTable(data, true))
		fmt.Fprintf(&sb, "<p style='color:#888;font-size:0.8em;'>Last updated: %s</p>", html.EscapeString(data.LastUpdated))
		return sb.String()
	}

	opts := chartOpts{
		Width: 900, Height: 320,
		Labels:     shortDates(data.Dates),
		Title:      fmt.Sprintf("Per-Visor Bandwidth (%d days reported)", len(data.Dates)),
		YAxisLabel: "daily bytes per visor, stacked",
		FormatY:    func(v float64) string { return formatBytesChart(uint64(v)) },
	}
	sb.WriteString(renderStackedAreaSVG(opts, series))
	if unreported > 0 {
		fmt.Fprintf(&sb, "<p style='color:#888;font-size:11px;'>%d of the %d selected visors reported no bandwidth to "+
			"Transport Discovery over this window and are listed below as <i>not reported</i> rather than charted as zero.</p>",
			unreported, len(visors))
	}
	sb.WriteString(renderVisorRankTable(&visorBandwidthData{Visors: visors, TotalVisors: data.TotalVisors}, true))
	fmt.Fprintf(&sb, "<p style='color:#888;font-size:0.8em;'>Last updated: %s</p>", html.EscapeString(data.LastUpdated))
	return sb.String()
}

// renderVisorBandwidthSources prints each half's source, since they are separate
// measurements.
func renderVisorBandwidthSources(data *visorBandwidthData) string {
	var sb strings.Builder
	for _, line := range []struct{ label, src string }{
		{"ranking", data.RankSrc},
		{"bandwidth", data.BandwidthSrc},
	} {
		if line.src == "" {
			continue
		}
		fmt.Fprintf(&sb, "<p style='color:#888;font-size:11px;'>%s — %s</p>",
			line.label, html.EscapeString(line.src))
	}
	return sb.String()
}

// renderVisorRankTable lists the visors and omits the column when withBandwidth is false,
// so no zeroes read as measurements.
func renderVisorRankTable(data *visorBandwidthData, withBandwidth bool) string {
	var sb strings.Builder
	sb.WriteString("<pre>")
	if withBandwidth {
		fmt.Fprintf(&sb, "%-4s %-66s %-11s %s\n", "#", "Public Key", "Transports", "Bandwidth")
	} else {
		fmt.Fprintf(&sb, "%-4s %-66s %s\n", "#", "Public Key", "Transports")
	}
	for i, v := range data.Visors {
		if withBandwidth {
			bw := "not reported"
			if v.Reported {
				bw = formatBytesChart(v.Total)
			}
			fmt.Fprintf(&sb, "%-4d %-66s %-11d %s\n", i+1, html.EscapeString(v.PK), v.Transports, bw)
			continue
		}
		fmt.Fprintf(&sb, "%-4d %-66s %d\n", i+1, html.EscapeString(v.PK), v.Transports)
	}
	sb.WriteString("</pre>")
	return sb.String()
}
