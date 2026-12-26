// Package visor pkg/visor/hypervisor_handlers_tpd_days_test.go c3-vis-core
package visor

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
)

// Folding the days as they are read gives the rows that the merged window gives.
func TestReduceTransportMetricDaysMatchesTheMergedWindow(t *testing.T) {
	dates := []string{"2026-12-26", "2026-12-25", "2026-12-24"}
	bw := func(date string, sent, recv uint64) []tpdstore.DailyEdgeBandwidth {
		return []tpdstore.DailyEdgeBandwidth{{Date: date,
			A: &tpdstore.EdgeBandwidth{Sent: sent, Recv: recv}, B: &tpdstore.EdgeBandwidth{Sent: recv, Recv: sent + 5}}}
	}
	days := [][]tpdstore.TransportMetric{
		{
			{ID: "a", Type: "stcpr", Live: true, Edges: []string{"p", "q"}, Latency: &tpdstore.TransportLatency{Avg: 7}, Daily: bw(dates[0], 10, 20)},
			{ID: "idle", Type: "sudph", Live: true, Edges: []string{"p", "r"}},
		},
		{{ID: "a", Type: "stcpr", Edges: []string{"p", "q"}, Daily: bw(dates[1], 100, 200)}},
		{{ID: "gone", Type: "dmsg", Edges: []string{"q", "r"}, Daily: bw(dates[2], 1000, 2000)}},
	}
	snap := &fakeSnapshot{leaves: map[string][]byte{}, at: time.Unix(1767225600, 0).UTC()}
	for i, date := range dates {
		for part := range days[i] {
			body, err := json.Marshal(days[i][part : part+1])
			require.NoError(t, err)
			snap.leaves[tpdstore.MetricsDayPartPath(date, part)] = cxoutils.Gzip(body)
		}
	}
	for _, n := range []int{1, 2, 3, 30} {
		for _, liveOnly := range []bool{false, true} {
			body, err := json.Marshal(tpdstore.MergeDailyMetrics(days[:min(n, 3)]))
			require.NoError(t, err)
			want, err := reduceTransportMetrics(body, 0, liveOnly)
			require.NoError(t, err)
			got, ts, err := reduceTransportMetricDays(snap, n, 0, liveOnly)
			require.NoError(t, err)
			require.Equal(t, want, got)
			require.Equal(t, snap.at, ts)
		}
	}
	got, _, err := reduceTransportMetricDays(snap, 3, 0, false)
	require.NoError(t, err)
	require.Equal(t, 3, got.Total)
	require.Equal(t, uint64(3330), got.NetworkBandwidth)

	_, _, err = reduceTransportMetricDays(&fakeSnapshot{leaves: map[string][]byte{}}, 1, 0, false)
	require.ErrorIs(t, err, ErrTPDMetricsNotReady)
}
