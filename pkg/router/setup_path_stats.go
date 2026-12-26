// Package router pkg/router/setup_path_stats.go c2-net-routing
//
// Visor-side counts of which setup path routes took, shown as route_setup in
// `visor state --select diag`.
package router

import "sync/atomic"

// SetupPathStats is the visor-side companion to the setup node's
// requests_by_kind: how this visor's own route setups were issued.
type SetupPathStats struct {
	// Batched is how many routes left inside a batched setup request.
	Batched uint64 `json:"batched"`
	// Singles is how many left on their own because no sibling dial to the
	// same exit was in the collection window.
	Singles uint64 `json:"singles"`
	// Fallback is how many fell back to a single request because the setup
	// node did not advertise batch-route-setup.
	Fallback uint64 `json:"fallback"`

	// OracleQueries counts queries sent, OracleShared dials sharing one, OracleHits cached
	// reads.
	OracleQueries uint64 `json:"oracle_queries"`
	OracleShared  uint64 `json:"oracle_shared"`
	OracleHits    uint64 `json:"oracle_hits"`
	// OracleClaimed counts dials given an unheld candidate, OracleCrowded those that fell back
	// to the best.
	OracleClaimed uint64 `json:"oracle_claimed"`
	OracleCrowded uint64 `json:"oracle_crowded"`
	// OracleExits / OracleLegs are the cache's current size: exits with a live
	// candidate set, and total candidates across them.
	OracleExits int `json:"oracle_exits"`
	OracleLegs  int `json:"oracle_legs"`

	// WarmHits / WarmMisses / WarmStored are the shared plan pool's counters —
	// the aux-leg side of the same planning work.
	WarmHits   uint64 `json:"warm_hits"`
	WarmMisses uint64 `json:"warm_misses"`
	WarmStored uint64 `json:"warm_stored"`

	// Cascade outcomes by dmsg or transport. Legacy is DialRouteGroup, where the setup node
	// installs each hop.
	CascadeOKDmsg          uint64 `json:"cascade_ok_dmsg"`
	CascadeOKTransport     uint64 `json:"cascade_ok_transport"`
	CascadeFailedDmsg      uint64 `json:"cascade_failed_dmsg"`
	CascadeFailedTransport uint64 `json:"cascade_failed_transport"`
	LegacyDmsg             uint64 `json:"legacy_dmsg"`
	LegacyTransport        uint64 `json:"legacy_transport"`
}

// cascadeCounters backs the Cascade* and Legacy* fields.
type cascadeCounters struct {
	okDmsg, okTransport, failedDmsg, failedTransport, legacyDmsg, legacyTransport atomic.Uint64
}

// SetupPathStats reports how this visor's route setups were issued. Safe on a
// partially initialized router: an absent subsystem contributes zeroes.
func (r *router) SetupPathStats() SetupPathStats {
	var s SetupPathStats
	if d, ok := r.conf.RouteGroupDialer.(*setupNodeDialer); ok && d != nil {
		b := d.batcher.stats()
		s.Batched, s.Singles, s.Fallback = b.Batched, b.Singles, b.Fallback
		c := &d.cascade
		s.CascadeOKDmsg, s.CascadeOKTransport = c.okDmsg.Load(), c.okTransport.Load()
		s.CascadeFailedDmsg, s.CascadeFailedTransport = c.failedDmsg.Load(), c.failedTransport.Load()
		s.LegacyDmsg, s.LegacyTransport = c.legacyDmsg.Load(), c.legacyTransport.Load()
	}
	o := r.oraclePlans.stats()
	s.OracleQueries, s.OracleShared, s.OracleHits = o.Queries, o.Shared, o.Hits
	s.OracleClaimed, s.OracleCrowded = o.Claimed, o.Crowded
	s.OracleExits, s.OracleLegs = o.Exits, o.Legs
	w := r.warmRoutes.stats()
	s.WarmHits, s.WarmMisses, s.WarmStored = w.Hits, w.Misses, w.Stored
	return s
}
