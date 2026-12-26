// Package router pkg/router/park_hysteresis.go c2-net-routing
package router

import (
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/transport"
)

// Adaptive parks start a minimum hold, so the bottleneck and latency-band controllers cannot
// flap a leg within a tick. An operator pin clears it.

// legParkMinHold is how long an adaptive park holds before re-admission, several
// data-progress ticks.
const legParkMinHoldDefault = 30 * time.Second

// adaptivePark is one leg's standing adaptive park: when it happened and the
// reason the controller named for it.
type adaptivePark struct {
	at     time.Time
	reason string
}

// noteAdaptivePark starts the hold on tpID. Every adaptive park site calls it, and operator
// parks do not.
func (rg *RouteGroup) noteAdaptivePark(tpID uuid.UUID, reason string) {
	if tpID == uuid.Nil {
		return
	}
	rg.adaptiveParkMu.Lock()
	defer rg.adaptiveParkMu.Unlock()
	if rg.adaptiveParks == nil {
		rg.adaptiveParks = make(map[uuid.UUID]adaptivePark)
	}
	// Keep the ORIGINAL park time: re-parking a leg that is already held must not
	// extend the hold indefinitely (that would turn a damper into a ratchet).
	if _, held := rg.adaptiveParks[tpID]; held {
		return
	}
	rg.adaptiveParks[tpID] = adaptivePark{at: time.Now(), reason: reason}
}

// adaptiveParkHeld reports whether tpID's adaptive park is still within its
// minimum hold, and the reason that park named.
func (rg *RouteGroup) adaptiveParkHeld(tpID uuid.UUID) (string, bool) {
	if tpID == uuid.Nil {
		return "", false
	}
	rg.adaptiveParkMu.Lock()
	defer rg.adaptiveParkMu.Unlock()
	p, ok := rg.adaptiveParks[tpID]
	if !ok {
		return "", false
	}
	if time.Since(p.at) >= LegParkMinHold() {
		return p.reason, false
	}
	return p.reason, true
}

// clearAdaptivePark drops tpID's park record when the leg is active again, by promoter or
// operator pin.
func (rg *RouteGroup) clearAdaptivePark(tpID uuid.UUID) {
	if tpID == uuid.Nil {
		return
	}
	rg.adaptiveParkMu.Lock()
	defer rg.adaptiveParkMu.Unlock()
	delete(rg.adaptiveParks, tpID)
}

// legTransportAt returns the transport riding leg idx, or nil. Takes rg.mu.
func (rg *RouteGroup) legTransportAt(idx int) *transport.ManagedTransport {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	if idx < 0 || idx >= len(rg.legs) {
		return nil
	}
	return rg.legs[idx].tp
}

// promoteLegAdaptive is the one path for adaptive promoters. It refuses during the hold and
// for the primary, tells the peer and logs the event.
func (rg *RouteGroup) promoteLegAdaptive(id uuid.UUID, reason string) bool {
	if rg.mux == nil || id == uuid.Nil {
		return false
	}
	if parkReason, held := rg.adaptiveParkHeld(id); held {
		rg.logger.Debugf("park-hysteresis: leg on %s stays parked (%s); %v hold not expired, refusing the adaptive re-admit (%s)",
			id, parkReason, LegParkMinHold(), reason)
		return false
	}
	idx, tp, ok := rg.setLegStandbyByID(id, false)
	if !ok {
		return false
	}
	rg.sendLegStateByID(id, false)
	rg.clearAdaptivePark(id)
	rg.noteLegEvent(MuxEventLegPromoted, reason, MuxByAdaptive, idx, rg.legCount(), tp, nil)
	return true
}
