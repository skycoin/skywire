// Package router pkg/router/network_stats.go c2-net-routing
package router

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

type networkStats struct {
	totalBandwidthSent     atomic.Uint64
	totalBandwidthReceived atomic.Uint64
	bandwidthReceived      atomic.Uint64
	latency                atomic.Uint32
	uploadSpeed            atomic.Uint32
	downloadSpeed          atomic.Uint32

	bandwidthReceivedRecStartMu sync.Mutex
	bandwidthReceivedRecStart   time.Time
}

func newNetworkStats() *networkStats {
	return &networkStats{
		bandwidthReceivedRecStart: time.Now().UTC(),
	}
}

func (s *networkStats) SetLatency(latency uint32) {
	s.latency.Store(latency)
}

func (s *networkStats) Latency() time.Duration {
	latencyMs := s.latency.Load()
	// the latency is store in uint32 of millisecond but time.Duration takes nanosecond
	return time.Duration(latencyMs * uint32(time.Millisecond.Nanoseconds())) //nolint: gosec
}

func (s *networkStats) SetUploadSpeed(speed uint32) {
	s.uploadSpeed.Store(speed)
}

func (s *networkStats) UploadSpeed() uint32 {
	return s.uploadSpeed.Load()
}

func (s *networkStats) SetDownloadSpeed(speed uint32) {
	s.downloadSpeed.Store(speed)
}

func (s *networkStats) DownloadSpeed() uint32 {
	return s.downloadSpeed.Load()
}

func (s *networkStats) BandwidthSent() uint64 {
	return s.totalBandwidthSent.Load()
}

func (s *networkStats) AddBandwidthSent(amount uint64) {
	s.totalBandwidthSent.Add(amount)
}

func (s *networkStats) BandwidthReceived() uint64 {
	return s.totalBandwidthReceived.Load()
}

func (s *networkStats) AddBandwidthReceived(amount uint64) {
	s.bandwidthReceived.Add(amount)
	s.totalBandwidthReceived.Add(amount)
}

func (s *networkStats) RemoteThroughput() int64 {
	return s.remoteThroughputAt(time.Now().UTC())
}

// remoteThroughputAt is RemoteThroughput with the time injected, for testing zero and
// backwards windows.
func (s *networkStats) remoteThroughputAt(now time.Time) int64 {

	s.bandwidthReceivedRecStartMu.Lock()
	timePassed := now.Sub(s.bandwidthReceivedRecStart)
	// Keep the window open when no time passed, as with coarse Windows timers, or the bytes are
	// lost.
	if timePassed > 0 {
		s.bandwidthReceivedRecStart = now
	}
	s.bandwidthReceivedRecStartMu.Unlock()

	if timePassed <= 0 {
		return 0
	}

	bandwidth := s.bandwidthReceived.Swap(0)
	throughput := float64(bandwidth) / timePassed.Seconds()

	// float64 to int64 of NaN or out of range is undefined, and this value is sent to the peer
	// in ping packets.
	if math.IsNaN(throughput) || throughput <= 0 {
		return 0
	}
	if throughput >= math.MaxInt64 {
		return math.MaxInt64
	}

	return int64(throughput)
}
