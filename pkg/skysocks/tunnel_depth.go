// Package skysocks pkg/skysocks/tunnel_depth.go c4-app-proxy — the per-tunnel queue depth,
//
// Per-tunnel queue depth from bandwidth-delay product, since near and far tunnels need
// different depths. Off by default (chunk.depth_dynamic, upload.depth_dynamic).
package skysocks

import (
	"math"
	"time"
)

const (
	// tunnelDepthMargin is added to the RTT, since the exit open and origin's first read also
	// delay a chunk and would leave the tunnel briefly empty.
	tunnelDepthMargin = 50 * time.Millisecond
	// rsDepthMin and rsDepthMax clamp the dynamic depth. The floor is the fixed depth, so a
	// dynamic run only adds queue.
	rsDepthMin = rsChunksPerTunnel
	rsDepthMax = 8
)

// bdpDepth is ceil(rate x delay / chunkBytes), clamped, where delay already includes
// tunnel.depth_margin. An unmeasured tunnel gets the floor.
func bdpDepth(rateBps float64, delay time.Duration, chunkBytes int64, lo, hi int) int {
	if lo < 1 {
		lo = 1
	}
	if hi < lo {
		hi = lo
	}
	if rateBps <= 0 || delay <= 0 || chunkBytes <= 0 {
		return lo
	}
	n := int(math.Ceil(rateBps * delay.Seconds() / float64(chunkBytes)))
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// tunnelDepth is the rounded-up mean depth over the tunnels, so total work in flight
// matches their sum. It is fallback when dynamic depth is off or nothing is measured.
func (c *Client) tunnelDepth(chunkBytes int64, up bool, fallback int) int {
	if up {
		if !setUploadDepthDynamic() {
			return fallback
		}
	} else if !setChunkDepthDynamic() {
		return fallback
	}
	sessions, meters := c.snubSnapshot()
	now := time.Now()
	margin := setTunnelDepthMargin()
	lo, hi := setChunkDepthMin(), setChunkDepthMax()
	sum, n := 0, 0
	for i, s := range sessions {
		m := meters[i]
		if s == nil || s.IsClosed() || m == nil || c.Standby(s) {
			continue
		}
		rate, _ := m.capacityDir(now, up)
		rtt, ok := m.rtt()
		if rate <= 0 || !ok {
			continue
		}
		sum += bdpDepth(rate, time.Duration(rtt*float64(time.Millisecond))+margin, chunkBytes, lo, hi)
		n++
	}
	if n == 0 {
		return fallback
	}
	return (sum + n - 1) / n
}
