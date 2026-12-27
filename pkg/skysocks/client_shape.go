// Package skysocks pkg/skysocks/client_shape.go c4-app-proxy
//
// The app half of the mux shape axis (docs/design/mux-shape-axis.md step 6). The router
// sends k on the polled snapshot because only the app can put streams on tunnels.
package skysocks

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/0magnet/yamux"
)

// shapeSourceMuxShape mirrors the router's unexported shapeSourceKnob, the ShapeSource of
// an operator's mux.shape.
const shapeSourceMuxShape = "mux.shape"

// tunnelTarget returns the active set's target and its source. An explicit mux.shape wins
// over tunnel.count.
func (c *Client) tunnelTarget() (int, string) {
	c.redialMu.Lock()
	defer c.redialMu.Unlock()
	if c.shapeSource == shapeSourceMuxShape && c.shapeTunnels >= 1 {
		return c.shapeTunnels, c.shapeSource
	}
	return c.target, shapeSourceAuto
}

// shapeSourceAuto is the ShapeSource of a session no explicit shape governs.
const shapeSourceAuto = "auto"

// applyShapeTarget installs the snapshot's shape target and reports whether it changed. A
// snapshot with no shape leaves it as is.
func (c *Client) applyShapeTarget(k int, source string) bool {
	if source == "" {
		return false
	}
	c.redialMu.Lock()
	defer c.redialMu.Unlock()
	if c.shapeTunnels == k && c.shapeSource == source {
		return false
	}
	c.shapeTunnels, c.shapeSource = k, source
	return true
}

// reconcileShape retries an explicit mux.shape each tick until busy tunnels can be parked.
// It is inert under auto and held by the app's freezes.
func (c *Client) reconcileShape() {
	if _, source := c.tunnelTarget(); source != shapeSourceMuxShape {
		return
	}
	if setPoolFreeze() || tunnelFreezeActive() {
		return
	}
	c.reconcileActiveSet("mux.shape convergence tick")
}

// markDraining stops new streams on the surplus busy active tunnels, worst RTT first. It
// marks exactly len(active)-target, parked once idle.
func (c *Client) markDraining(target int, reason string) {
	c.sessionsMu.Lock()
	type ranked struct {
		s   *yamux.Session
		rtt float64
	}
	live := make([]ranked, 0, len(c.sessions))
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() || c.standby[s] {
			continue
		}
		rtt, ok := c.meterRTTLocked(s)
		if !ok {
			rtt = math.MaxFloat64 // never measured: the least evidence of anything
		}
		live = append(live, ranked{s, rtt})
	}
	surplus := len(live) - target
	if surplus <= 0 {
		c.draining = nil
		c.sessionsMu.Unlock()
		return
	}
	slices.SortStableFunc(live, func(a, b ranked) int {
		return cmp.Compare(b.rtt, a.rtt)
	})
	next := make(map[*yamux.Session]bool, surplus)
	for i := range surplus {
		next[live[i].s] = true
	}
	changed := len(next) != len(c.draining)
	for s := range next {
		if !c.draining[s] {
			changed = true
			break
		}
	}
	c.draining = next
	c.sessionsMu.Unlock()
	if changed && c.appCl != nil {
		c.appCl.Log().Infof("Draining %d active tunnel(s) the shape wants parked (%s); they take no new stream", surplus, reason)
	}
}

// clearDraining lets every drained tunnel carry again — the target grew, or the
// active set already matches it.
func (c *Client) clearDraining() {
	c.sessionsMu.Lock()
	c.draining = nil
	c.sessionsMu.Unlock()
}

// drainingCount is how many active tunnels are being drained toward a park.
func (c *Client) drainingCount() int {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	return len(c.draining)
}

// shapeReason labels a reconcile with the target that asked for it.
func shapeReason(target int, source, reason string) string {
	if source == shapeSourceMuxShape {
		return fmt.Sprintf("reconcile: mux.shape wants %d active tunnel(s) (%s)", target, reason)
	}
	return fmt.Sprintf("reconcile: active set against tunnel.count=%d (%s)", target, reason)
}
