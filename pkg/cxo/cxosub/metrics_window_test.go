// Package cxosub pkg/cxo/cxosub/metrics_window_test.go c2-net-cxo
package cxosub

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMetricsWindowBounds(t *testing.T) {
	for _, tc := range []struct {
		now, oldest, next string
		days              int
	}{
		{"2026-12-26T12:00:00Z", "2026-12-26", "2026-12-27T00:10:00Z", 1},
		{"2026-12-26T12:00:00Z", "2026-12-20", "2026-12-27T00:10:00Z", 7},
		// The publisher has not written the new day yet.
		{"2026-12-27T00:04:00Z", "2026-12-26", "2026-12-27T00:10:00Z", 1},
		{"2026-12-27T00:10:00Z", "2026-12-27", "2026-12-28T00:10:00Z", 1},
		{"2027-01-01T01:00:00+02:00", "2026-12-31", "2027-01-01T00:10:00Z", 1},
	} {
		now, err := time.Parse(time.RFC3339, tc.now)
		require.NoError(t, err)
		oldest, next := metricsWindowBounds(now, tc.days)
		assert.Equal(t, tc.oldest, oldest, tc.now)
		assert.Equal(t, tc.next, next.Format(time.RFC3339), tc.now)
	}
	assert.True(t, metricsDayBefore("2026-12-25", "2026-12-26"))
	for _, name := range []string{"2026-12-26", "2026-12-27", "metrics", "day", "7", "part", "0000"} {
		assert.False(t, metricsDayBefore(name, "2026-12-26"), name)
	}
}

func TestMetricsWindowWiden(t *testing.T) {
	m := NewManager(Deps{}, time.Minute)
	defer m.Close()
	m.AcquireMetricsFor(TabMetrics, 1)
	f := m.feeds[FeedTPDMetrics]
	f.snapMu.Lock()
	f.filled = true
	f.snapMu.Unlock()

	m.AcquireMetricsFor(TabMetrics, 1)
	assert.True(t, m.filled(FeedTPDMetrics), "the same window needs no new session")
	m.AcquireMetricsFor(TabMetrics, 7)
	assert.False(t, m.filled(FeedTPDMetrics), "one day must not be read as seven")
	assert.Len(t, f.restart, 1)

	w := f.metricsWindowOpen(FeedTPDMetrics, time.Now())
	defer w.close()
	assert.Equal(t, 7, w.days)
	assert.Empty(t, f.restart)
	assert.Nil(t, f.metricsWindowOpen(FeedTPDUptime, time.Now()).skip)
}

// The snapshot of a released feed was kept until the process ended.
func TestMetricsSnapshotDroppedAfterRelease(t *testing.T) {
	m := NewManager(Deps{}, time.Minute)
	defer m.Close()
	assert.Equal(t, metricsFeedGrace, m.graceFor(FeedTPDMetrics))
	assert.Equal(t, m.grace, m.graceFor(FeedTPDUptime))

	m.AcquireMetricsFor(TabTransportMetrics, 30)
	f := m.feeds[FeedTPDMetrics]
	f.snapMu.Lock()
	f.snapshot, f.filled = map[string][]byte{"metrics/day/2026-12-26/part/0000": {1}}, true
	f.snapMu.Unlock()
	m.ReleaseFor(TabTransportMetrics)
	require.True(t, feedHasStopTimer(m, FeedTPDMetrics))
	m.mu.Lock()
	f.stopTimer.Reset(0)
	m.mu.Unlock()
	require.Eventually(t, func() bool {
		f.snapMu.RLock()
		defer f.snapMu.RUnlock()
		return f.snapshot == nil && !f.filled && f.metricsDays == 0
	}, 5*time.Second, 5*time.Millisecond)
}

// The visualizer reads services and dmsg clients on every refresh, and must
// not pull the metrics with them.
func TestVisualizerTabHoldsNoMetrics(t *testing.T) {
	assert.NotContains(t, tabFeedDeps[TabNetworkVisualizer], FeedTPDMetrics)
}
