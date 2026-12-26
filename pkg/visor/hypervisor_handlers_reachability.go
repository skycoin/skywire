// Package visor pkg/visor/hypervisor_handlers_reachability.go c3-vis-core
// HTTP handlers for the Reachability tab: skywire-route ping, dmsg ping and a remote
// /health fetch over dmsg.
package visor

import (
	"time"
)

// pingTargetResp is the latencies plus stats computed server-side for the UI.
type pingTargetResp struct {
	Target       string  `json:"target"`
	LatenciesMs  []int64 `json:"latencies_ms"`
	MinMs        int64   `json:"min_ms"`
	MaxMs        int64   `json:"max_ms"`
	MeanMs       int64   `json:"mean_ms"`
	SuccessCount int     `json:"success_count"`
}

// summarizeLatencies builds the UI shape from latencies. A zero duration marks a failed
// try.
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
