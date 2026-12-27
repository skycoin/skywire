// Package cxosub pkg/cxo/cxosub/metrics_window.go c2-net-cxo
// Limits the metrics feed to the days its readers ask for. All 30 days are
// several hundred MB, and most readers want the newest one.
package cxosub

import (
	"errors"
	"time"
)

// metricsFeedGrace keeps the metrics feed after its last reader. A first sync
// can outlast one request, and a page asks again while it waits.
const metricsFeedGrace = 5 * time.Minute

// metricsDaySettle is how long after UTC midnight the newest day is still
// yesterday, since the publisher writes the new day on its next tick.
const metricsDaySettle = 10 * time.Minute

// errSessionRestart ends a session whose metrics window no longer fits.
var errSessionRestart = errors.New("metrics window changed")

// graceFor is how long feed fk is kept after its last release.
func (m *Manager) graceFor(fk Feed) time.Duration {
	if fk == FeedTPDMetrics {
		return max(m.grace, metricsFeedGrace)
	}
	return m.grace
}

// AcquireMetricsFor is AcquireFor for a reader of the newest days of
// FeedTPDMetrics. AcquireFor alone gives one day. Release with ReleaseFor.
func (m *Manager) AcquireMetricsFor(tab Tab, days int) {
	if m == nil {
		return
	}
	m.mu.Lock()
	f, ok := m.feeds[FeedTPDMetrics]
	if !ok {
		f = newManagedFeed()
		m.feeds[FeedTPDMetrics] = f
	}
	f.metricsWindowWiden(days)
	for _, fk := range tabFeedDeps[tab] {
		m.acquireFeedLocked(fk)
	}
	m.mu.Unlock()
}

// metricsWindowWiden makes the feed carry at least days days. A wider window
// starts the running session over, and the feed counts as unfilled until then.
func (f *managedFeed) metricsWindowWiden(days int) {
	f.snapMu.Lock()
	defer f.snapMu.Unlock()
	if days <= max(f.metricsDays, 1) {
		return
	}
	f.metricsDays = days
	f.filled = false
	select {
	case f.restart <- struct{}{}:
	default:
	}
}

// snapshotDrop frees the snapshot of a feed nobody holds and forgets how many
// days its readers wanted.
func (f *managedFeed) snapshotDrop() {
	f.snapMu.Lock()
	defer f.snapMu.Unlock()
	f.snapshot, f.filled, f.metricsDays = nil, false, 0
}

// metricsWindow is the part of the metrics feed one session fetches. For any
// other feed skip and passed are nil, which leaves nothing out.
type metricsWindow struct {
	days   int
	skip   func(name string) bool
	passed <-chan time.Time // the next day began
	timer  *time.Timer
}

func (w metricsWindow) close() {
	if w.timer != nil {
		w.timer.Stop()
	}
}

// metricsWindowOpen returns the window for a session that starts at now.
func (f *managedFeed) metricsWindowOpen(fk Feed, now time.Time) metricsWindow {
	if fk != FeedTPDMetrics {
		return metricsWindow{}
	}
	select {
	case <-f.restart: // this session starts with the wider window
	default:
	}
	f.snapMu.RLock()
	days := max(f.metricsDays, 1)
	f.snapMu.RUnlock()

	oldest, next := metricsWindowBounds(now, days)
	timer := time.NewTimer(next.Sub(now))
	return metricsWindow{
		days:   days,
		skip:   func(name string) bool { return metricsDayBefore(name, oldest) },
		passed: timer.C,
		timer:  timer,
	}
}

// metricsWindowBounds returns the oldest date of a window of days days at now,
// and when the window moves on by a day.
func metricsWindowBounds(now time.Time, days int) (oldest string, next time.Time) {
	settled := now.UTC().Add(-metricsDaySettle)
	today := time.Date(settled.Year(), settled.Month(), settled.Day(), 0, 0, 0, 0, time.UTC)
	return today.AddDate(0, 0, 1-days).Format(time.DateOnly), today.AddDate(0, 0, 1).Add(metricsDaySettle)
}

// metricsDayBefore reports whether name is a calendar date before oldest. The
// feed names each day's subtree by its date, and other names are kept.
func metricsDayBefore(name, oldest string) bool {
	if _, err := time.Parse(time.DateOnly, name); err != nil {
		return false
	}
	return name < oldest
}
