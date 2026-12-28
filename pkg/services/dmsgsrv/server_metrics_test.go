// Tests that the gauges of the server metrics move as expected.
package dmsgsrv

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
)

var _ metrics.Metrics = (*serverMetrics)(nil)

// exercise calls every Metrics method, including an out-of-range delta, so a panic fails
// the test.
func exercise(m metrics.Metrics) {
	m.SetClientsCount(7)
	m.SetPacketsPerSecond(100)
	m.SetPacketsPerMinute(6000)
	for _, d := range []metrics.DeltaType{metrics.DeltaConnect, metrics.DeltaDisconnect, metrics.DeltaFailed, metrics.DeltaType(42)} {
		m.RecordSession(d)
		m.RecordStream(d)
	}
}

func TestServerMetricsExercise(t *testing.T) {
	m := newServerMetrics()
	require.NotNil(t, m)
	require.NotPanics(t, func() { exercise(m) })
}

func TestServerMetricsSetters(t *testing.T) {
	m := newServerMetrics()
	m.SetClientsCount(42)
	m.SetPacketsPerSecond(13)
	m.SetPacketsPerMinute(99)

	require.Equal(t, int64(42), m.clientsCount.Val())
	require.Equal(t, uint64(13), m.packetsPerSecond.Val())
	require.Equal(t, uint64(99), m.packetsPerMinute.Val())
}

func TestServerMetricsRecordSessionActiveCount(t *testing.T) {
	m := newServerMetrics()

	// Two connects, then one disconnect -> net +1 active session.
	m.RecordSession(metrics.DeltaConnect)
	m.RecordSession(metrics.DeltaConnect)
	m.RecordSession(metrics.DeltaDisconnect)
	require.Equal(t, int64(1), m.activeSessions.Val())

	// DeltaFailed / invalid delta don't touch the active gauge.
	m.RecordSession(metrics.DeltaFailed)
	m.RecordSession(metrics.DeltaType(99))
	require.Equal(t, int64(1), m.activeSessions.Val())
}

func TestServerMetricsRecordStreamActiveCount(t *testing.T) {
	m := newServerMetrics()

	m.RecordStream(metrics.DeltaConnect)
	m.RecordStream(metrics.DeltaConnect)
	m.RecordStream(metrics.DeltaConnect)
	m.RecordStream(metrics.DeltaDisconnect)
	require.Equal(t, int64(2), m.activeStreams.Val())

	m.RecordStream(metrics.DeltaFailed)
	m.RecordStream(metrics.DeltaType(-7))
	require.Equal(t, int64(2), m.activeStreams.Val())
}
