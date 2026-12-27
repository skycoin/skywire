// Package router pkg/router/route_group_close_hold.go c2-net-routing
//
// Lets a close from the peer wait for the data that still travels on the other legs.
package router

import (
	"bytes"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/routing"
)

// closeHoldMax bounds the wait for a leg that lost its close packet. It is below
// closeRoutineTimeout, since the peer waits for the answer.
const closeHoldMax = time.Second

// closeHold collects the legs on which the peer's close has arrived. A leg keeps its
// order, so data sent before the close is here once every leg has brought it.
type closeHold struct {
	mu     sync.Mutex
	legs   map[routing.RouteID]bool
	finish func()
	timer  *time.Timer
}

// closeHoldStart notes the close that came in on the consume rule id. It returns true
// when finish runs later, or already ran, and false when the caller closes at once.
func (rg *RouteGroup) closeHoldStart(id routing.RouteID, finish func()) bool {
	if rg.isCloseInitiator() || rg.isClosed() || rg.isRemoteClosed() {
		return false
	}
	awaited := rg.closeHoldLegs()

	h := &rg.closeHold
	h.mu.Lock()
	if h.legs == nil {
		h.legs = make(map[routing.RouteID]bool)
	}
	h.legs[id] = true
	waiting := false
	for _, leg := range awaited {
		waiting = waiting || !h.legs[leg]
	}
	if h.timer == nil {
		if !waiting {
			h.mu.Unlock()
			return false
		}
		h.finish = finish
		h.timer = time.AfterFunc(closeHoldMax, rg.closeHoldEnd)
	}
	h.mu.Unlock()

	if !waiting {
		rg.closeHoldEnd()
	}
	return true
}

// closeHoldLegs is the consume rules of the legs that can still bring data.
func (rg *RouteGroup) closeHoldLegs() []routing.RouteID {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	var ids []routing.RouteID
	for i := range rg.legs {
		leg := rg.legs[i]
		if leg.rvs != nil && anyLiveTransport(rg.legs[i:i+1]) {
			ids = append(ids, leg.rvs.KeyRouteID())
		}
	}
	for _, rule := range rg.rvsOnly {
		if rule != nil {
			ids = append(ids, rule.KeyRouteID())
		}
	}
	return ids
}

// closeHoldEnd closes the group now if a close is waiting.
func (rg *RouteGroup) closeHoldEnd() {
	h := &rg.closeHold
	h.mu.Lock()
	finish := h.finish
	h.finish = nil
	if finish != nil {
		h.timer.Stop()
	}
	h.mu.Unlock()
	if finish != nil {
		finish()
	}
}

// closeEarlyMax bounds what a peer can make this visor keep.
const closeEarlyMax = 16

// closeEarlyKeep keeps a close for a group that is still being set up. Dropping it would
// leave this side waiting for a peer that has gone.
func (r *router) closeEarlyKeep(desc routing.RouteDescriptor, packet routing.Packet) bool {
	r.mx.Lock()
	defer r.mx.Unlock()
	rg := r.rgsRaw[desc]
	if rg == nil {
		return false
	}
	if len(rg.closeEarly) < closeEarlyMax {
		rg.closeEarly = append(rg.closeEarly, bytes.Clone(packet))
	}
	return true
}
