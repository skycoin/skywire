// Package dmsgsrv pkg/services/dmsgsrv/server_metrics.go c3-vis-appsvc
package dmsgsrv

import (
	"log"

	victoria "github.com/0magnet/metrics"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
	"github.com/skycoin/skywire/pkg/metricsutil"
)

// serverMetrics exports the metrics of the dmsg server. It is not in the metrics package,
// because every dmsg client imports that one.
type serverMetrics struct {
	packetsPerMinute   *metricsutil.VictoriaMetricsUintGaugeWrapper
	packetsPerSecond   *metricsutil.VictoriaMetricsUintGaugeWrapper
	clientsCount       *metricsutil.VictoriaMetricsIntGaugeWrapper
	activeSessions     *metricsutil.VictoriaMetricsIntGaugeWrapper
	successfulSessions *victoria.Counter
	failedSessions     *victoria.Counter
	activeStreams      *metricsutil.VictoriaMetricsIntGaugeWrapper
	successfulStreams  *victoria.Counter
	failedStreams      *victoria.Counter
}

// newServerMetrics returns the Victoria Metrics implementation of Metrics.
func newServerMetrics() *serverMetrics {
	return &serverMetrics{
		packetsPerMinute:   metricsutil.NewVictoriaMetricsUintGauge("dmsg_server_packets_per_minute"),
		packetsPerSecond:   metricsutil.NewVictoriaMetricsUintGauge("dmsg_server_packets_per_second"),
		clientsCount:       metricsutil.NewVictoriaMetricsIntGauge("dmsg_server_clients_count"),
		activeSessions:     metricsutil.NewVictoriaMetricsIntGauge("dmsg_server_vm_active_sessions_count"),
		successfulSessions: victoria.GetOrCreateCounter("dmsg_server_vm_session_success_total"),
		failedSessions:     victoria.GetOrCreateCounter("dmsg_server_vm_session_fail_total"),
		activeStreams:      metricsutil.NewVictoriaMetricsIntGauge("dmsg_server_vm_active_streams_count"),
		successfulStreams:  victoria.GetOrCreateCounter("dmsg_server_vm_stream_success_total"),
		failedStreams:      victoria.GetOrCreateCounter("dmsg_server_vm_stream_fail_total"),
	}
}

// SetPacketsPerMinute implements `Metrics`.
func (m *serverMetrics) SetPacketsPerMinute(val uint64) {
	m.packetsPerMinute.Set(val)
}

// SetPacketsPerSecond implements `Metrics`.
func (m *serverMetrics) SetPacketsPerSecond(val uint64) {
	m.packetsPerSecond.Set(val)
}

// SetClientsCount implements `Metrics`.
func (m *serverMetrics) SetClientsCount(val int64) {
	m.clientsCount.Set(val)
}

// RecordSession implements `Metrics`.
func (m *serverMetrics) RecordSession(delta metrics.DeltaType) {
	switch delta {
	case 0:
		m.failedSessions.Inc()
	case 1:
		m.successfulSessions.Inc()
		m.activeSessions.Inc()
	case -1:
		m.activeSessions.Dec()
	default:
		log.Printf("RecordSession: invalid delta: %d", delta)
	}
}

// RecordStream implements Metrics.
func (m *serverMetrics) RecordStream(delta metrics.DeltaType) {
	switch delta {
	case 0:
		m.failedStreams.Inc()
	case 1:
		m.successfulStreams.Inc()
		m.activeStreams.Inc()
	case -1:
		m.activeStreams.Dec()
	default:
		log.Printf("RecordStream: invalid delta: %d", delta)
	}
}
