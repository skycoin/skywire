// Package router pkg/router/transport_close.go c2-net-routing
//
// Rules on route groups when a transport under them closes. A removed transport is acted
// on at once, since a download may not write for seconds and so would not notice.
package router

import (
	"fmt"

	"github.com/google/uuid"
)

// anyLiveTransport reports whether any leg can still carry a packet. A group with none
// cannot receive a close reply, so it must not wait for one.
func anyLiveTransport(legs []groupLeg) bool {
	for _, lg := range legs {
		if tp := lg.tp; tp != nil && !tp.Closed() {
			return true
		}
	}
	return false
}

// handleTransportClosed prunes the legs on tpID and returns their count. If tpID carried
// every leg the group is closed, so the session above it does not linger.
func (rg *RouteGroup) handleTransportClosed(tpID uuid.UUID) int {
	if tpID == uuid.Nil || rg.isClosed() {
		return 0
	}

	rg.mu.Lock()
	legs := len(rg.legs)
	hit := 0
	for _, lg := range rg.legs {
		tp := lg.tp
		if tpEntryID(tp) == tpID {
			hit++
		}
	}
	rg.mu.Unlock()

	if hit == 0 {
		return 0
	}

	if hit < legs {
		return rg.pruneDeadLegs([]uuid.UUID{tpID},
			fmt.Sprintf("transport %v closed under the leg", tpID), "transport-closed")
	}

	rg.setCloseReason(fmt.Sprintf("transport %v closed under the group's only leg", tpID))
	// Close on a new goroutine, since close hooks must not block and rg.Close broadcasts
	// close packets first.
	go func() { rg.Close() }() //nolint:errcheck,gosec
	return hit
}

// closeLegsOnTransport is the transport-close hook. It runs off the caller's goroutine,
// since sendKeepAlive may hold rg.mu there. It returns 0, which the manager ignores.
func (r *router) closeLegsOnTransport(tpID uuid.UUID) int {
	go r.ruleOnTransportClosed(tpID)
	return 0
}

// ruleOnTransportClosed hands tpID to every route group this router holds and
// returns the number of legs that rode it.
func (r *router) ruleOnTransportClosed(tpID uuid.UUID) int {
	r.mx.Lock()
	groups := make([]*RouteGroup, 0, len(r.rgsNs)+len(r.rgsRaw))
	for _, nrg := range r.rgsNs {
		if nrg != nil && nrg.rg != nil {
			groups = append(groups, nrg.rg)
		}
	}
	for _, rg := range r.rgsRaw {
		if rg != nil {
			groups = append(groups, rg)
		}
	}
	r.mx.Unlock()

	// Outside r.mx: handleTransportClosed takes rg.mu and can start a close,
	// and the close path calls back into the router to drop the group.
	legs := 0
	for _, rg := range groups {
		legs += rg.handleTransportClosed(tpID)
	}
	if legs > 0 {
		r.logger.Infof("transport %v closed: ruled on %d route-group leg(s) at the close", tpID, legs)
	}
	return legs
}
