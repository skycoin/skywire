// Package visor pkg/visor/hypervisor_handlers_reachability.go c3-vis-core
//
// HTTP handlers for the per-visor Reachability tab: skywire-route
// ping (DialPing + Ping + StopPing), dmsg ping (DialDmsgPing +
// DmsgPing + StopDmsgPing), and a remote /health fetch over dmsg.
// All three wrap RPC methods that already exist on Visor; this file
// just exposes them to the UI's HTTP API.
package visor

import (
	"time"
)

// pingTargetResp wraps the latency array + computed summary stats
// the UI renders. Mean/min/max are computed server-side so the UI
// stays a thin viewer.
type pingTargetResp struct {
	Target       string  `json:"target"`
	LatenciesMs  []int64 `json:"latencies_ms"`
	MinMs        int64   `json:"min_ms"`
	MaxMs        int64   `json:"max_ms"`
	MeanMs       int64   `json:"mean_ms"`
	SuccessCount int     `json:"success_count"`
}

// summarizeLatencies folds a []time.Duration into the wire shape the
// UI expects. Successful tries = entries with non-zero duration; the
// CLI-side ping protocol fills 0 for failures, so this preserves the
// same convention.
func summarizeLatencies(target string, ds []time.Duration) pingTargetResp {
	out := pingTargetResp{
		Target:      target,
		LatenciesMs: make([]int64, 0, len(ds)),
	}
	if len(ds) == 0 {
		return out
	}
	var sum, mn, mx int64
	mn = -1
	for _, d := range ds {
		ms := d.Milliseconds()
		out.LatenciesMs = append(out.LatenciesMs, ms)
		if d > 0 {
			out.SuccessCount++
			sum += ms
			if mn < 0 || ms < mn {
				mn = ms
			}
			if ms > mx {
				mx = ms
			}
		}
	}
	if out.SuccessCount > 0 {
		out.MinMs = mn
		out.MaxMs = mx
		out.MeanMs = sum / int64(out.SuccessCount)
	}
	return out
}
