// Package rewardsserver pkg/deployment/rewards/server/stats_tui_uptime.go c3-app-rewards
//
// Per-visor uptime bars like `cli ut tpd graph`. It reads the same sources in-process,
// as importing clirpc is a cycle, and uses pkg/uptimestats glyphs.
package rewardsserver

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cxo/cxosub"
	"github.com/skycoin/skywire/pkg/uptimestats"
)

const (
	// uptimeGraphHours is the window drawn. One block per hour fits tuiWidth, and wider would
	// overflow 80 columns.
	uptimeGraphHours = 72
	// uptimeFetchMaxAge bounds how often the tracker dump is pulled. The
	// underlying data advances one five-minute slot at a time.
	uptimeFetchMaxAge = 10 * time.Minute
	// uptimeCXODays picks uptimes/days/<n> from TPD's {1,7,30}. 30 is what clirpc maps
	// /uptimes?v=v3 to.
	uptimeCXODays = 30
)

// uptimeGraphRow is one visor's line, in the order the command emits.
type uptimeGraphRow struct {
	PK      string
	Version string
	Online  bool
	// Bar is uptimeGraphHours block glyphs, oldest hour on the left.
	Bar string
	// OnlineSlots of TotalSlots five-minute slots in the window.
	OnlineSlots, TotalSlots int
}

// uptimeGraphStats is the panel's data.
type uptimeGraphStats struct {
	Rows    []uptimeGraphRow
	Hours   int
	EndedAt time.Time
	Src     string
	Err     string
}

// uptimeEntriesCache memoizes the tracker dump across the two panels that
// read it. Megabytes, and both would otherwise pull it per page load.
var uptimeEntriesCache struct {
	sync.Mutex
	at      time.Time
	entries []uptimestats.VisorSummary
	src     string
	err     error
}

// fetchUptimeEntries returns the v3 uptime dump and its source, CXO first then dmsg HTTP.
// Only v3 has the per-5-minute bitmaps.
func fetchUptimeEntries() ([]uptimestats.VisorSummary, string, error) {
	uptimeEntriesCache.Lock()
	defer uptimeEntriesCache.Unlock()
	if uptimeEntriesCache.entries != nil && time.Since(uptimeEntriesCache.at) <= uptimeFetchMaxAge {
		return uptimeEntriesCache.entries, uptimeEntriesCache.src, nil
	}
	// Cache a failure only briefly, as a lost dmsg session is transient.
	if uptimeEntriesCache.err != nil && time.Since(uptimeEntriesCache.at) <= time.Minute {
		return nil, "", uptimeEntriesCache.err
	}

	leaf := fmt.Sprintf("uptimes/days/%d", uptimeCXODays)
	entries, src, err := cxoUptimeEntries(leaf)
	if err != nil {
		httpURL := strings.TrimSuffix(deployment.Prod.TransportDiscovery, "/") + "/uptimes?v=v3"
		label := httpStatsSource("/uptimes?v=v3", err.Error())
		var out []uptimestats.VisorSummary
		if hErr := statsGetJSON(httpURL, &out); hErr != nil {
			uptimeEntriesCache.at, uptimeEntriesCache.err = time.Now(), hErr
			return nil, "", hErr
		}
		entries, src = out, label.String()
	}

	uptimeEntriesCache.at = time.Now()
	if len(entries) == 0 {
		uptimeEntriesCache.err = fmt.Errorf("the uptime tracker returned no visors")
		return nil, "", uptimeEntriesCache.err
	}
	uptimeEntriesCache.entries, uptimeEntriesCache.src, uptimeEntriesCache.err = entries, src, nil
	return entries, src, nil
}

// cxoUptimeEntries reads one uptimes/days/<n> leaf from tpd-uptime. It validates by
// parsing, not size, since dmsg reads can be truncated.
func cxoUptimeEntries(leaf string) ([]uptimestats.VisorSummary, string, error) {
	body, ts, err := statsCXOFeedLeaf(cxosub.FeedTPDUptime, cxosub.TabUptime, leaf)
	if err != nil {
		return nil, "", err
	}
	var out []uptimestats.VisorSummary
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, "", fmt.Errorf("parse failed: %w", err)
	}
	if len(out) == 0 {
		return nil, "", fmt.Errorf("the uptime leaf carried no visors")
	}
	return out, statsSource{Via: "CXO", Path: leaf, At: ts}.String(), nil
}

// gatherUptimeGraph builds the rows. Ordering is the command's — sorted
// by public key — so a row here and a row from the CLI are the same row.
func gatherUptimeGraph() uptimeGraphStats {
	s := uptimeGraphStats{Hours: uptimeGraphHours}

	entries, src, err := fetchUptimeEntries()
	if err != nil {
		s.Err = err.Error()
		return s
	}
	now := time.Now().UTC()
	s.EndedAt = now
	start := now.Add(-time.Duration(uptimeGraphHours) * time.Hour)
	totalSlots := uptimeGraphHours * uptimestats.TimelineSlotsPerHour

	sorted := make([]uptimestats.VisorSummary, len(entries))
	copy(sorted, entries)
	slices.SortFunc(sorted, func(a, b uptimestats.VisorSummary) int {
		return cmp.Compare(a.PK.Hex(), b.PK.Hex())
	})

	for _, e := range sorted {
		if len(e.Timeline) == 0 {
			// Skip it, since a blank bar would read as 72 hours offline rather than no timeline.
			continue
		}
		s.Rows = append(s.Rows, uptimeGraphRow{
			PK:          e.PK.Hex(),
			Version:     e.Version,
			Online:      e.Online,
			Bar:         uptimestats.RollingBar(e.Timeline, now, uptimeGraphHours),
			OnlineSlots: uptimestats.CountOnlineSlots(e.Timeline, start, now),
			TotalSlots:  totalSlots,
		})
	}
	if len(s.Rows) == 0 {
		s.Err = "the uptime tracker returned no visor timelines"
		return s
	}
	s.Src = src + " — uptime tracker v3 timelines, the data `skywire cli ut tpd graph` renders"
	return s
}

// renderUptimeGraphPanelANSI draws per-visor bars on two lines each, so the whole public
// key fits.
func renderUptimeGraphPanelANSI(s uptimeGraphStats) string {
	const title = "UPTIME TIMELINE"
	width := tuiWidth

	if s.Err != "" {
		return tuiMissing(title, s.Err) + "\n"
	}
	if len(s.Rows) == 0 {
		return tuiMissing(title, "no data returned") + "\n"
	}

	var b strings.Builder
	b.WriteString(tuiRule(fmt.Sprintf("%s — ut tpd graph, last %dh", title, s.Hours), width))
	b.WriteString(fmt.Sprintf("  %sone block per hour, oldest left · %s%s\n",
		aDim, s.EndedAt.Format("2006-01-02 15:04 UTC"), aReset))
	b.WriteString(fmt.Sprintf("  %sdensity: ' ' none  ░ ≤3  ▒ ≤6  ▓ ≤9  █ 12 of 12 five-minute slots%s\n",
		aDim, aReset))
	b.WriteString(tuiHourRuler(s.Hours))

	full := 0
	for _, r := range s.Rows {
		pct := 0.0
		if r.TotalSlots > 0 {
			pct = 100 * float64(r.OnlineSlots) / float64(r.TotalSlots)
		}
		col := aGreen
		switch {
		case pct >= 99.5:
			full++
		case pct < 50:
			col = aRed
		case pct < 90:
			col = aYellow
		}
		ver := r.Version
		if ver == "" {
			ver = "—"
		}
		// The version goes on the key line, as the bar line is full and keys are never shortened.
		b.WriteString(fmt.Sprintf("  %s%s %s%s\n", aDim, r.PK, ver, aReset))
		// Use one SGR pair per bar, or per-glyph color would bloat the HTML.
		b.WriteString(fmt.Sprintf("  %s%s%s %s%3.0f%%%s\n",
			col, r.Bar, aReset, aBold, pct, aReset))
	}
	b.WriteString(tuiWrap(fmt.Sprintf("  %d visors with a timeline · %d up for the whole "+
		"window · liveness, NOT the uptime figure rewards use (skywire#4533)",
		len(s.Rows), full)))
	b.WriteString(tuiSource(s.Src))
	b.WriteString(tuiClose(width))
	b.WriteString("\n")
	return b.String()
}

// tuiHourRuler draws hour-offset ticks above the bars, so an outage can be dated.
func tuiHourRuler(hours int) string {
	if hours <= 0 {
		return ""
	}
	const step = 12
	ticks := []rune(strings.Repeat(" ", hours))
	labels := []rune(strings.Repeat(" ", hours))
	for off := hours; off >= 0; off -= step {
		col := hours - off
		if col >= hours {
			col = hours - 1
		}
		ticks[col] = '┬'
		lb := []rune(fmt.Sprintf("-%dh", off))
		if off == 0 {
			lb = []rune("now")
		}
		start := col
		if start+len(lb) > hours {
			start = hours - len(lb)
		}
		if start < 0 {
			continue
		}
		copy(labels[start:], lb)
	}
	return aDim + "  " + string(ticks) + aReset + "\n" +
		aDim + "  " + string(labels) + aReset + "\n"
}
