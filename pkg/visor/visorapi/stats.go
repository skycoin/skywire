// Package visorapi pkg/visor/visorapi/stats.go c3-vis-core
package visorapi

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/stats"
)

// LoadStats is a cheap resource snapshot (load, mem, root disk) for `hv ls --load`, set on
// every Summary without a sampling interval.
type LoadStats struct {
	Load1           float64 `json:"load1"`
	Load5           float64 `json:"load5"`
	Load15          float64 `json:"load15"`
	CPUCores        int     `json:"cpu_cores"`
	MemUsedPercent  float64 `json:"mem_used_percent"`
	DiskUsedPercent float64 `json:"disk_used_percent"`
	// HostUptime is the host's uptime in seconds, so the offline alerts
	// can tell a reboot from a network outage.
	HostUptime uint64 `json:"host_uptime_seconds,omitempty"`
	// RootReadOnly, StorageIOErrors and LastStorageIOError are the
	// storage health signs of a failing SD card (pkg/alerts.CheckStorage).
	RootReadOnly       bool   `json:"root_read_only,omitempty"`
	StorageIOErrors    int    `json:"storage_io_errors,omitempty"`
	LastStorageIOError string `json:"last_storage_io_error,omitempty"`
}

// HostStatsInfo is host and visor process resource use for /visors/<pk>/host-stats. All
// byte counts are bytes, scaled by the UI.
type HostStatsInfo struct {
	// Host identity (mostly static; useful as a header above the
	// graphs so the user knows which box they're looking at).
	Hostname      string `json:"hostname,omitempty"`
	OS            string `json:"os,omitempty"`
	Platform      string `json:"platform,omitempty"`
	Arch          string `json:"arch,omitempty"`
	UptimeSeconds uint64 `json:"uptime_seconds,omitempty"`

	// CPU
	CPUPercent      float64 `json:"cpu_percent"`
	CPUCount        int     `json:"cpu_count"`
	CPULogicalCount int     `json:"cpu_logical_count"`

	// Memory (bytes)
	MemTotal     uint64  `json:"mem_total"`
	MemUsed      uint64  `json:"mem_used"`
	MemAvailable uint64  `json:"mem_available"`
	MemPercent   float64 `json:"mem_percent"`
	SwapTotal    uint64  `json:"swap_total,omitempty"`
	SwapUsed     uint64  `json:"swap_used,omitempty"`
	SwapPercent  float64 `json:"swap_percent,omitempty"`

	// Disk figures cover the root filesystem only.
	DiskTotal   uint64  `json:"disk_total,omitempty"`
	DiskUsed    uint64  `json:"disk_used,omitempty"`
	DiskFree    uint64  `json:"disk_free,omitempty"`
	DiskPercent float64 `json:"disk_percent,omitempty"`

	// Network counts are cumulative over all interfaces since boot, so the client diffs them for
	// Bps.
	NetBytesSent   uint64 `json:"net_bytes_sent"`
	NetBytesRecv   uint64 `json:"net_bytes_recv"`
	NetPacketsSent uint64 `json:"net_packets_sent,omitempty"`
	NetPacketsRecv uint64 `json:"net_packets_recv,omitempty"`

	// Visor process specifics. Process is nil when we can't read
	// our own /proc entry (rare; surface as null in JSON).
	Process *ProcessStatsInfo `json:"process,omitempty"`
}

// ProcessStatsInfo is the visor process's slice of HostStats —
// what process.NewProcess(os.Getpid()) returns from gopsutil.
type ProcessStatsInfo struct {
	PID         int32   `json:"pid"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemRSS      uint64  `json:"mem_rss"`
	MemVMS      uint64  `json:"mem_vms,omitempty"`
	NumThreads  int32   `json:"num_threads,omitempty"`
	NumFDs      int32   `json:"num_fds,omitempty"`
	StartTimeMS int64   `json:"start_time_ms,omitempty"`
	OpenConns   int     `json:"open_conns,omitempty"`
}

// LocalTransportStatsResponse is the wire shape of LocalTransportStats. Only add fields,
// independent of the bbolt schema.
type LocalTransportStatsResponse struct {
	// Transports is the per-transport rollup, busiest (sent+recv) first.
	Transports []*stats.TransportRecord `json:"transports"`
	// FetchedAt is when the snapshot was assembled. Lets the
	// hvui surface a "last sample" timestamp.
	FetchedAt time.Time `json:"fetched_at"`
}

// LocalUptimeResponse is the wire shape of LocalUptimeStats. Tier names are open ended,
// dates are UTC and bitmaps 288 chars ('.' online).
type LocalUptimeResponse struct {
	Tiers     map[string]map[string]string `json:"tiers"`
	Since     time.Time                    `json:"since"`
	Until     time.Time                    `json:"until"`
	FetchedAt time.Time                    `json:"fetched_at"`
}

// LocalUptimeArgs is the request. Empty Since and Until mean a 7-day window ending now, as
// the logserver's /stats/uptime does.
type LocalUptimeArgs struct {
	Since time.Time `json:"since,omitempty"`
	Until time.Time `json:"until,omitempty"`
}

// BandwidthTestConfig contains parameters for bandwidth testing
type BandwidthTestConfig struct {
	PK         cipher.PubKey
	Duration   time.Duration // How long to run the test
	PacketSize int           // Size of each packet in KB
	LocalRoute bool          // Use local route calculation
}

// BandwidthResult contains the results of a bandwidth test
type BandwidthResult struct {
	BytesSent     uint64        `json:"bytes_sent"`
	BytesReceived uint64        `json:"bytes_received"`
	Duration      time.Duration `json:"duration"`
	UploadSpeed   float64       `json:"upload_speed_kbps"`   // KB/s
	DownloadSpeed float64       `json:"download_speed_kbps"` // KB/s
}
