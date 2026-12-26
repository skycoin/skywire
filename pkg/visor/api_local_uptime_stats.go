// Package visor pkg/visor/api_local_uptime_stats.go c3-vis-core
// Local tier uptime API, in the shape of GET /stats/uptime (288 five-minute slots per day,
// '.' online and ' ' offline).
package visor

import (
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/visor/stats"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// localUptimeDefaultWindow is the default `since`, kept equal to the logserver's
// defaultHistoryWindow.
const localUptimeDefaultWindow = 7 * 24 * time.Hour

// LocalUptimeStats returns tier uptime bitmaps, with empty Tiers and no error if stats are
// not initialized.
func (v *Visor) LocalUptimeStats(args visorapi.LocalUptimeArgs) (*visorapi.LocalUptimeResponse, error) {
	now := time.Now().UTC()
	until := args.Until
	if until.IsZero() {
		until = now
	} else {
		until = until.UTC()
	}
	since := args.Since
	if since.IsZero() {
		since = until.Add(-localUptimeDefaultWindow)
	} else {
		since = since.UTC()
	}
	if since.After(until) {
		return nil, errors.New("since must be <= until")
	}

	resp := &visorapi.LocalUptimeResponse{
		Tiers:     map[string]map[string]string{},
		Since:     since,
		Until:     until,
		FetchedAt: now,
	}

	if v.statsTracker == nil {
		return resp, nil
	}
	store := v.statsTracker.Store()
	if store == nil {
		return resp, nil
	}

	tiers, err := store.TierNames()
	if err != nil {
		return nil, err
	}

	sinceKey := since.Format("2006-01-02")
	untilKey := until.Format("2006-01-02")

	for _, tier := range tiers {
		dates, err := store.TierDates(tier)
		if err != nil {
			continue
		}
		view := make(map[string]string)
		for _, date := range dates {
			if date < sinceKey || date > untilKey {
				continue
			}
			d, err := time.Parse("2006-01-02", date)
			if err != nil {
				continue
			}
			bm, err := store.TierBitmap(tier, d)
			if err != nil {
				continue
			}
			view[date] = stats.Render(bm)
		}
		if len(view) > 0 {
			resp.Tiers[tier] = view
		}
	}
	return resp, nil
}
