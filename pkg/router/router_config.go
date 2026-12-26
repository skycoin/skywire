// Package router pkg/router/router_config.go c2-net-routing
// router_config.go contains setters, config methods, and Close.
package router

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// SetupIsTrusted checks if setup node is trusted.
func (r *router) SetupIsTrusted(sPK cipher.PubKey) bool {
	_, ok := r.trustedVisors[sPK]
	return ok
}

// SetMinHop set minhop when visor running
func (r *router) SetMinHop(minhop uint16) {
	r.minHopsMu.Lock()
	defer r.minHopsMu.Unlock()
	r.conf.MinHops = minhop
	r.logger.Infof("SetMinHop: %v", minhop)
}

// MinHops is the visor-global minimum hop count, read under SetMinHop's lock since the API
// can change it during dials.
func (r *router) MinHops() uint16 {
	r.minHopsMu.RLock()
	defer r.minHopsMu.RUnlock()
	return r.conf.MinHops
}

// EffectiveMinHops is the strictest of per-dial and global min-hops. A per-dial 0 means
// inherit, not "no constraint".
func (r *router) EffectiveMinHops(opts *DialOptions) uint16 {
	effective := r.MinHops()
	if opts == nil {
		return effective
	}
	for _, perDial := range []int{opts.MinHops, opts.EffectiveMinHops(true), opts.EffectiveMinHops(false)} {
		if perDial > 0 && uint16(perDial) > effective { //nolint:gosec // CLI/RPC values are small
			effective = uint16(perDial) //nolint:gosec // bounded by the comparison above
		}
	}
	return effective
}

// SetExistingTPOnly sets whether to only use existing transports for routing.
// When true, no new transports will be created when dialing routes.
func (r *router) SetExistingTPOnly(enabled bool) {
	r.existingTpOnly.Store(enabled)
	r.logger.Infof("SetExistingTPOnly: %v", enabled)
}

// SetForceLocalRoutes sets whether to skip the route finder and use local route calculation.
// When true, routes are calculated locally using transport manager and TPD data.
func (r *router) SetForceLocalRoutes(enabled bool) {
	r.forceLocalRoutes.Store(enabled)
	r.logger.Infof("SetForceLocalRoutes: %v", enabled)
}

// SetMuxMode sets the weight distribution mode for mux transport selection.
// Propagates to all active route groups with mux enabled.
func (r *router) SetMuxMode(mode WeightMode) {
	r.muxMode = mode
	// Propagate to active route groups
	r.mx.Lock()
	for _, nrg := range r.rgsNs {
		rg := nrg.rg
		if rg.mux != nil && rg.mux.tpSelector != nil {
			rg.mux.tpSelector.SetMode(mode)
			rg.mux.tpSelector.Rebuild(rg.legs)
		}
	}
	r.mx.Unlock()
	r.logger.Infof("SetMuxMode: %v", mode)
}

// ResponderBulkSpread reports whether a mux responder spreads downloads by capacity.
// Default true (router_serve.go).
func (r *router) ResponderBulkSpread() bool {
	return r.responderBulkSpread.Load()
}

// SetResponderBulkSpread toggles bulk-spread for new groups. SetMuxMode still overrides
// live ones.
func (r *router) SetResponderBulkSpread(on bool) {
	r.responderBulkSpread.Store(on)
	r.logger.Infof("SetResponderBulkSpread: %v", on)
}

// GetExistingTPOnly returns the current value of the existing-tp-only flag.
func (r *router) GetExistingTPOnly() bool {
	return r.existingTpOnly.Load()
}

// GetForceLocalRoutes returns the current value of the force-local-routes flag.
func (r *router) GetForceLocalRoutes() bool {
	return r.forceLocalRoutes.Load()
}

// GetLastRouteCalcTime returns the time it took to calculate the last local route.
func (r *router) GetLastRouteCalcTime() time.Duration {
	return time.Duration(r.lastRouteCalcTime.Load())
}

// Close safely stops Router.
func (r *router) Close() error {
	if r == nil {
		return nil
	}

	r.logger.Debug("Closing all App connections and RouteGroups")
	r.once.Do(func() {
		close(r.done)
		r.mx.Lock()
		close(r.accept)
		r.mx.Unlock()
	})
	if err := r.sl.Close(); err != nil {
		r.logger.WithError(err).Warnf("closing route_manager returned error")
		return err
	}

	return nil
}

func (r *router) isTpdExist(rPK cipher.PubKey) bool {
	// Count only open transports, or a stale direct one downgrades MinHops to 1 and yields a
	// route that fails setup.
	for _, netType := range []types.Type{types.STCPR, types.SUDPH, types.DMSG} {
		if tp, err := r.tm.GetTransport(rPK, netType); err == nil && !tp.Closed() {
			return true
		}
	}
	return false
}

// DialHook returns Config.DialHook (nil without policy), so non-router dial paths can use
// it.
func (r *router) DialHook() DialHook {
	return r.conf.DialHook
}
