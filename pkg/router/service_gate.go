// Package router pkg/router/service_gate.go c2-net-routing
//
// Parks a route group's service loops while idle to save CPU. Loops that must fire on
// silence are not gated.
package router

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// serviceWake broadcasts to parked loops. signal is on the data path, so it takes the mutex
// only if one is parked.
type serviceWake struct {
	parked atomic.Int32

	mu sync.Mutex
	ch chan struct{}
}

// wait returns the channel closed by the next signal. Take it before checking the gate, or
// a wake is lost.
func (w *serviceWake) wait() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ch == nil {
		w.ch = make(chan struct{})
	}
	return w.ch
}

// signal releases every parked loop. A no-op when none is parked.
func (w *serviceWake) signal() {
	if w.parked.Load() == 0 {
		return
	}
	w.mu.Lock()
	if w.ch != nil {
		close(w.ch)
		w.ch = nil
	}
	w.mu.Unlock()
}

// signalServiceWake releases parked loops. Call it from the write, inbound and leg-append
// paths.
func (rg *RouteGroup) signalServiceWake() {
	rg.wake.signal()
}

// idleSuspendGrace is how long after the last send a group stays awake before
// its traffic-gated loops may park, or 0 when suspension is switched off.
func (rg *RouteGroup) idleSuspendGrace() time.Duration {
	return rg.knDur(routersettings.MuxIdleSuspendGrace)
}

// muxDormant is true with nothing unacked or gapped and no recent traffic, receive too, to
// avoid churn.
func (rg *RouteGroup) muxDormant() bool {
	grace := rg.idleSuspendGrace()
	if grace <= 0 {
		return false // suspension disabled
	}
	m := rg.mux
	if m == nil {
		return false
	}
	if m.retxBuf != nil {
		if _, ok := m.retxBuf.MaxSeq(); ok {
			return false // unacked data outstanding
		}
	}
	if m.reorderBuf != nil {
		if m.reorderBuf.Pending() > 0 || m.reorderBuf.GapAge() > 0 {
			return false // an open frontier gap is exactly reorder-stall's job
		}
	}
	if recentlyActive(rg.lastSent.Load(), grace) || recentlyActive(rg.lastRecv.Load(), grace) {
		return false
	}
	return true
}

// recentlyActive reports whether a UnixNano activity stamp falls inside grace.
// A zero stamp means the event has never happened.
func recentlyActive(stamp int64, grace time.Duration) bool {
	return stamp != 0 && time.Since(time.Unix(0, stamp)) < grace
}

// singleLegDormant reports fewer than two legs, so the per-leg loops from index 1 have no
// work.
func (rg *RouteGroup) singleLegDormant() bool {
	if rg.idleSuspendGrace() <= 0 {
		return false // suspension disabled
	}
	rg.mu.Lock()
	n := len(rg.legs)
	rg.mu.Unlock()
	return n < 2
}
