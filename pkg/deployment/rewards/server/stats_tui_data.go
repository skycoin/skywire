// Package rewardsserver pkg/deployment/rewards/server/stats_tui_data.go c3-app-rewards
//
// Data gathering for the statistics panel. Each source is fetched independently, CXO
// first then HTTP, and records its failure and which one answered.
package rewardsserver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/skycoin/skywire/deployment"
	tpdapi "github.com/skycoin/skywire/pkg/deployment/tpd/api"
)

// gatherStatsTUI collects everything the panel draws. It never returns an
// error: a failed source becomes a named absence in the rendering.
func gatherStatsTUI() statsTUIData {
	var d statsTUIData
	tpdURL := strings.TrimSuffix(deployment.Prod.TransportDiscovery, "/")

	// Use the small aggregate and keep its verdict. The transports-per-visor histogram needs
	// the completeness stamp (#4513) and partial-read flag (#4542).
	var verdict tpSampleVerdict
	if stats, src, err := cxoNetworkStats(); err == nil {
		d.Transports, d.ByType, d.UniqueVisors = stats.Total, stats.ByType, stats.UniqueVisors
		d.CountsSrc = src.String()
		verdict = tpSampleVerdict{
			Total: stats.Total, Complete: stats.Complete, Confidence: stats.Confidence,
			Partial: stats.Partial, MissingBatches: stats.MissingBatches, Known: true,
		}
	} else {
		d.CountsSrc = httpStatsSource("/all-transports/stats", err.Error()).String()
		// The HTTP body has no completeness stamp, so treat it as complete. Refusing it would
		// gate the panel off whenever CXO is cold.
		var stats struct {
			TotalTransports int            `json:"total_transports"`
			ByType          map[string]int `json:"by_type"`
			UniqueVisors    int            `json:"unique_visors"`
			Partial         bool           `json:"partial"`
			MissingBatches  int            `json:"missing_batches"`
		}
		if hErr := statsGetJSON(tpdURL+"/all-transports/stats", &stats); hErr != nil {
			d.CountsErr = hErr.Error()
		} else {
			d.Transports, d.ByType, d.UniqueVisors = stats.TotalTransports, stats.ByType, stats.UniqueVisors
			verdict = tpSampleVerdict{
				Total: stats.TotalTransports, Complete: true, Confidence: "unstamped",
				Partial: stats.Partial, MissingBatches: stats.MissingBatches, Known: true,
			}
		}
	}

	// stats/daily is only 2.7 KB for bandwidth and latency, against tens of megabytes for
	// the per-transport route.
	if daily, src, err := cxoDailyStats(); err == nil {
		d.Daily = tuiDaysFromCXO(daily)
		d.DailySrc = src.String()
	} else {
		d.DailySrc = httpStatsSource("/metric?days=30", err.Error()).String()
		var metric struct {
			Daily []struct {
				Date      string  `json:"date"`
				Bandwidth uint64  `json:"bandwidth"`
				Latency   float64 `json:"latency"`
				ByType    map[string]struct {
					Bandwidth uint64 `json:"bandwidth"`
				} `json:"by_type"`
			} `json:"daily"`
		}
		if hErr := statsGetJSON(fmt.Sprintf("%s/metric?days=30", tpdURL), &metric); hErr != nil {
			d.DailyErr = hErr.Error()
		} else {
			// TPD returns newest-first; a time axis has to run oldest to newest
			// or every chart reads backwards.
			for _, m := range slices.Backward(metric.Daily) {

				day := statsTUIDay{Date: m.Date, Bandwidth: m.Bandwidth, Latency: m.Latency,
					ByType: make(map[string]uint64, len(m.ByType))}
				for t, v := range m.ByType {
					day.ByType[t] = v.Bandwidth
				}
				d.Daily = append(d.Daily, day)
			}
		}
	}

	// Fleet version histogram — 300 bytes.
	if versions, src, err := cxoVersionStats(); err == nil {
		d.Versions = versions.Versions
		d.VersionsSrc = src.String()
	} else {
		d.VersionsSrc = httpStatsSource("/version", err.Error()).String()
		versions := map[string]int{}
		if hErr := statsGetJSON(tpdURL+"/version", &versions); hErr != nil {
			d.VersionsErr = hErr.Error()
		} else {
			d.Versions = versions
		}
	}

	// Visors online shares the SVG chart's cache so the ~2 MB dump is pulled once. Set the
	// error on failure so the section never vanishes silently.
	if series, err := fetchLivenessSeries(); err != nil {
		d.LivenessErr = err.Error()
	} else {
		d.Liveness = livenessToTUIDays(series)
	}

	d.Dmsg = gatherDmsgStats()
	d.Coverage = gatherServiceCoverage()

	// Each setup node's /stats over dmsg is not survey-gated, so no whitelisting is needed.
	d.SetupNodes = gatherSetupNodeStats()

	// Transports per visor, judged against the aggregate read above.
	d.PerVisor = gatherTransportsPerVisor(tpdURL, verdict)

	// The per-visor uptime bars `ut tpd graph` draws, from the same dump
	// the liveness plot sums — pulled once, in-process, for both.
	d.UptimeGraph = gatherUptimeGraph()

	// Architecture, from the operator surveys. TPD has no arch field.
	d.Arch = gatherArchStats()

	return d
}

// tuiDaysFromCXO converts stats/daily into per-day rows, oldest first. The feed is
// newest first and charts would read backwards.
func tuiDaysFromCXO(d *tpdapi.DailyStats) []statsTUIDay {
	out := make([]statsTUIDay, 0, len(d.Daily))
	for _, m := range slices.Backward(d.Daily) {

		day := statsTUIDay{
			Date:      m.Date,
			Bandwidth: m.Bandwidth,
			Latency:   m.Latency,
			ByType:    make(map[string]uint64, len(m.ByType)),
		}
		for t, v := range m.ByType {
			if v == nil {
				continue
			}
			day.ByType[t] = v.Bandwidth
		}
		out = append(out, day)
	}
	return out
}

// livenessToTUIDays regroups the flat slot series into per-day runs, which is
// the shape the panel's x-axis labels are built from.
func livenessToTUIDays(s *livenessSeries) []statsTUILivenessDay {
	if s == nil || len(s.Counts) == 0 {
		return nil
	}
	var out []statsTUILivenessDay
	for i, c := range s.Counts {
		date := ""
		if i < len(s.Dates) {
			date = s.Dates[i]
		}
		if len(out) == 0 || out[len(out)-1].Date != date {
			out = append(out, statsTUILivenessDay{Date: date})
		}
		out[len(out)-1].Slots = append(out[len(out)-1].Slots, c)
	}
	return out
}

// statsGetJSON fetches and decodes a JSON body. A truncated 200 over dmsg fails to parse
// and is reported, never partially believed.
func statsGetJSON(url string, v any) error {
	resp, err := statsHTTPGet(url)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read failed: %w", err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("parse failed: %w", err)
	}
	return nil
}
