// Package rewardsserver pkg/deployment/rewards/server/liveness.go c3-app-rewards
package rewardsserver

import (
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"
	"sync"
	"time"
)

// Visors online over time, summed per five-minute slot from the uptime tracker's per-visor
// daily timelines of 288 slots, where '.' means online.

const (
	// livenessSlotsPerDay is the timeline's fixed resolution: 288 five-minute
	// slots covering 24 hours.
	livenessSlotsPerDay = 288
	// livenessOnline is the character the tracker writes for an online slot.
	livenessOnline = '.'
	// livenessCacheMaxAge bounds how often the ~2 MB tracker dump is pulled.
	livenessCacheMaxAge = 10 * time.Minute
)

// livenessSeries is the summed column counts plus the labels for each slot.
type livenessSeries struct {
	// Counts[i] is the number of visors online in slot i, oldest first.
	Counts []int
	// Dates[i] is the calendar date slot i belongs to.
	Dates []string
	// DayStarts indexes the first slot of each day, for the x-axis ticks.
	DayStarts []int
	// Visors is how many visors carried a timeline at all.
	Visors int
}

// livenessCache memoizes the tracker dump; it is megabytes and the underlying
// data only advances one five-minute slot at a time.
var livenessCache struct {
	sync.Mutex
	at     time.Time
	series *livenessSeries
	err    error
}

// utGraphVisor is one visor's entry in `ut tpd graph --json`.
type utGraphVisor struct {
	PK string `json:"pk"`
	// Timeline maps a date to a 288-character slot string.
	Timeline map[string]string `json:"timeline"`
}

// fetchLivenessSeries sums the tracker's timelines by slot. It reads the shared in-process
// fetch, so the ~2 MB dump is pulled once for this plot and the timeline panel.
func fetchLivenessSeries() (*livenessSeries, error) {
	livenessCache.Lock()
	defer livenessCache.Unlock()
	if livenessCache.series != nil && time.Since(livenessCache.at) <= livenessCacheMaxAge {
		return livenessCache.series, nil
	}
	if livenessCache.err != nil && time.Since(livenessCache.at) <= time.Minute {
		return nil, livenessCache.err
	}

	entries, _, err := fetchUptimeEntries()
	if err != nil {
		livenessCache.at, livenessCache.err = time.Now(), fmt.Errorf("uptime tracker query failed: %w", err)
		return nil, livenessCache.err
	}
	visors := make([]utGraphVisor, 0, len(entries))
	for _, e := range entries {
		visors = append(visors, utGraphVisor{PK: e.PK.Hex(), Timeline: e.Timeline})
	}
	series, err := sumLivenessTimelines(visors)
	livenessCache.at = time.Now()
	if err != nil {
		livenessCache.err = err
		return nil, err
	}
	livenessCache.series, livenessCache.err = series, nil
	return series, nil
}

// parseLivenessSeries sums the timelines of a raw graph body. It takes JSON so trimming
// can be tested against a recorded response.
func parseLivenessSeries(raw []byte) (*livenessSeries, error) {
	var visors []utGraphVisor
	if err := json.Unmarshal(raw, &visors); err != nil {
		return nil, fmt.Errorf("failed to parse uptime tracker graph: %w", err)
	}
	return sumLivenessTimelines(visors)
}

// sumLivenessTimelines is the summing and trimming, over already-decoded
// timelines.
func sumLivenessTimelines(visors []utGraphVisor) (*livenessSeries, error) {
	// Collect the dates present, sorted, so the series reads left to right.
	dateSet := make(map[string]struct{})
	counted := 0
	for _, v := range visors {
		if len(v.Timeline) == 0 {
			continue
		}
		counted++
		for d := range v.Timeline {
			dateSet[d] = struct{}{}
		}
	}
	if counted == 0 {
		return nil, fmt.Errorf("uptime tracker returned no visor timelines")
	}
	dates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		dates = append(dates, d)
	}
	slices.Sort(dates)

	dayIndex := make(map[string]int, len(dates))
	for i, d := range dates {
		dayIndex[d] = i
	}
	counts := make([]int, len(dates)*livenessSlotsPerDay)
	for _, v := range visors {
		for d, tl := range v.Timeline {
			base, ok := dayIndex[d]
			if !ok {
				continue
			}
			base *= livenessSlotsPerDay
			for i := 0; i < len(tl) && i < livenessSlotsPerDay; i++ {
				if tl[i] == livenessOnline {
					counts[base+i]++
				}
			}
		}
	}

	// Today's timeline is padded to 24 hours, so trim trailing zeroes or the network would
	// appear to go dark at a midnight that has not arrived.
	end := len(counts)
	for end > 0 && counts[end-1] == 0 {
		end--
	}
	if end == 0 {
		return nil, fmt.Errorf("uptime tracker timelines recorded no online slots")
	}

	// The last slot is still being written and plots as a cliff. Drop slots under half the
	// prior hour's median, at most maxPartialTrim, so a real outage still charts.
	const (
		maxPartialTrim  = 6  // 30 minutes at 5-minute resolution
		medianWindow    = 12 // one hour
		partialFraction = 0.5
	)
	for dropped := 0; dropped < maxPartialTrim && end > medianWindow+1; dropped++ {
		lo := end - 1 - medianWindow
		ref := medianOf(counts[lo : end-1])
		if ref <= 0 || float64(counts[end-1]) >= partialFraction*float64(ref) {
			break
		}
		end--
	}
	counts = counts[:end]

	slotDates := make([]string, len(counts))
	var dayStarts []int
	for i := range counts {
		day := i / livenessSlotsPerDay
		slotDates[i] = dates[day]
		if i%livenessSlotsPerDay == 0 {
			dayStarts = append(dayStarts, i)
		}
	}
	return &livenessSeries{Counts: counts, Dates: slotDates, DayStarts: dayStarts, Visors: counted}, nil
}

// renderLivenessChart draws "visors online", never "uptime", as the timeline disagrees
// with the daily percentage rewards use (#4533).
func renderLivenessChart(s *livenessSeries, err error) string {
	if err != nil {
		return fmt.Sprintf("<h3>Visors Online</h3><p style='color:#FF6384;'>Visors-online series unavailable: %s</p>",
			html.EscapeString(err.Error()))
	}

	vals := make([]float64, len(s.Counts))
	minOn, maxOn := s.Counts[0], s.Counts[0]
	for i, c := range s.Counts {
		vals[i] = float64(c)
		if c < minOn {
			minOn = c
		}
		if c > maxOn {
			maxOn = c
		}
	}

	labels := make([]string, len(s.Dates))
	copy(labels, s.Dates)
	for i := range labels {
		labels[i] = shortSlotLabel(labels[i], i)
	}

	opts := chartOpts{
		Width: 900, Height: 260,
		Labels:  labels,
		XTicks:  s.DayStarts,
		Title:   fmt.Sprintf("Visors Online (%d days, 5-minute resolution)", len(s.DayStarts)),
		FormatY: func(v float64) string { return fmt.Sprintf("%.0f", v) },
		YAxisLabel: fmt.Sprintf("visors reporting online, of %d with a recorded timeline — range %d to %d",
			s.Visors, minOn, maxOn),
	}
	out := renderLineSVG(opts, []chartSeries{{
		Name:  "visors online",
		Color: "#4BC0C0",
		Vals:  vals,
		Note:  fmt.Sprintf("%d–%d online", minOn, maxOn),
	}}, nil)
	out += "<p style='color:#888;font-size:11px;'>Source: uptime tracker per-visor timelines " +
		"(<code>ut tpd graph</code>), 288 five-minute slots per day, summed across visors. " +
		"This is a <b>liveness count, not uptime</b>: the timeline disagrees with the same endpoint's " +
		"daily percentage for intermittent visors (skywire#4533), and the reward calculation uses the " +
		"daily percentage. The current day is trimmed at the last observed slot rather than padded to midnight.</p>"
	return out
}

// shortSlotLabel keeps the year on the first tick only.
func shortSlotLabel(date string, i int) string {
	if i == 0 {
		return date
	}
	parts := strings.Split(date, "-")
	if len(parts) == 3 {
		return parts[1] + "-" + parts[2]
	}
	return date
}

// medianOf returns the median of a slice without disturbing the caller's
// ordering — the series is time-ordered and must stay that way.
func medianOf(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	c := make([]int, len(xs))
	copy(c, xs)
	slices.Sort(c)
	return c[len(c)/2]
}
