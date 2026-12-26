// Package stats pkg/visor/stats/schema.go c3-vis-core
package stats

import (
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// SchemaVersion is the current bbolt layout version. Bumped on any
// breaking change to bucket layout or record shape.
const SchemaVersion = 1

// TransportRecord is the per-transport rollup, keyed by transport ID. The day-start baseline
// is only in memory, so a restart loses at most one sample interval.
type TransportRecord struct {
	ID        uuid.UUID       `json:"id"`
	Edges     []cipher.PubKey `json:"edges"`
	Type      string          `json:"type"`
	Label     string          `json:"label,omitempty"`
	FirstSeen time.Time       `json:"first_seen"`
	LastSeen  time.Time       `json:"last_seen"`
	Current   *LiveSnapshot   `json:"current,omitempty"`
	Daily     []DailyRollup   `json:"daily,omitempty"`
}

// LiveSnapshot is a transport's latest observation. An empty Type (old visors) makes TPD
// skip uptime only.
type LiveSnapshot struct {
	SentBytes uint64 `json:"sent_bytes"`
	RecvBytes uint64 `json:"recv_bytes"`
	// Tracked peak goodput in bytes/sec, which the cumulative counters cannot give.
	ThroughputBps float64   `json:"throughput_bps,omitempty"`
	LatencyMinMS  float64   `json:"latency_min_ms,omitempty"`
	LatencyMaxMS  float64   `json:"latency_max_ms,omitempty"`
	LatencyAvgMS  float64   `json:"latency_avg_ms,omitempty"`
	SampledAt     time.Time `json:"sampled_at"`
	Type          string    `json:"type,omitempty"`
	// SameNetwork marks a transport to a visor on this one's own network;
	// its bytes are not paid for. Sent as telemetrywire.TypeFlagSameNetwork.
	SameNetwork bool `json:"same_network,omitempty"`
}

// DailyRollup is the sealed per-day view, with bandwidth as deltas from the day-start
// baseline.
type DailyRollup struct {
	Date         string  `json:"date"` // YYYY-MM-DD UTC
	SentBytes    uint64  `json:"sent_bytes"`
	RecvBytes    uint64  `json:"recv_bytes"`
	LatencyMinMS float64 `json:"latency_min_ms,omitempty"`
	LatencyMaxMS float64 `json:"latency_max_ms,omitempty"`
	LatencyAvgMS float64 `json:"latency_avg_ms,omitempty"`
	Samples      uint32  `json:"samples"`
}
