// Package router pkg/router/pool_legs.go c2-net-routing
//
// Seeds standby tunnels' hop plans into warmRoutePool, so aux legs skip the route-finder.
// Plans are shared, never rules (docs/design/shared-warm-route-pool.md).
package router

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// poolPlanSeedCap bounds the standby routes offered per seed (pool.plan_seed_cap).
func poolPlanSeedCap() int { return routersettings.PoolPlanSeedCap.Int() }

// poolPlanAdmitted applies pool.max_hops, pool.tp_types and pool.exclude_pks. The defaults
// admit everything.
func poolPlanAdmitted(log *logging.Logger, port routing.Port, fwd []routing.Hop, tp *transport.ManagedTransport) bool {
	if max := routersettings.PoolMaxHops.Int(); max > 0 && len(fwd) > max {
		if log != nil {
			log.Debugf("pool plan from standby group :%d skipped: %d hops over pool.max_hops=%d", port, len(fwd), max)
		}
		return false
	}
	if types := routersettings.PoolTpTypes.Strings(); len(types) > 0 && tp != nil {
		want := string(tp.Entry.Type)
		ok := slices.Contains(types, want)
		if !ok {
			if log != nil {
				log.Debugf("pool plan from standby group :%d skipped: first hop type %q not in pool.tp_types", port, want)
			}
			return false
		}
	}
	if excl := routersettings.PoolExcludePKs.Strings(); len(excl) > 0 {
		bad := make(map[string]struct{}, len(excl))
		for _, pk := range excl {
			bad[pk] = struct{}{}
		}
		for _, h := range fwd {
			if _, hit := bad[h.From.Hex()]; hit {
				if log != nil {
					log.Debugf("pool plan from standby group :%d skipped: hop touches an excluded pk", port)
				}
				return false
			}
			if _, hit := bad[h.To.Hex()]; hit {
				if log != nil {
					log.Debugf("pool plan from standby group :%d skipped: hop touches an excluded pk", port)
				}
				return false
			}
		}
	}
	return true
}

// tunnelRoleStandby labels a tunnel held ready. Only these are borrowed.
const tunnelRoleStandby = "standby"

// poolLegPlan is one standby tunnel's route, offered as an aux-leg plan for an
// active tunnel of the same app to the same exit.
type poolLegPlan struct {
	fwd, rev []routing.Hop
	firstTp  uuid.UUID
	// port is the standby group's own port — desc.DstPort(), which is what
	// `proxy mux info` prints and what `--tunnel` names.
	port routing.Port
	// latencyMS is the tunnel's measured end-to-end route latency (the leg
	// liveness EWMA, else the first-hop transport RTT). 0 = never measured.
	latencyMS float64
	// throughputBps is the first hop's observed capacity prior.
	throughputBps float64
	// dupOf is the sibling tunnel with the same hop path, set only under
	// pool.allow_duplicate_route. 0 means distinct.
	dupOf routing.Port
}

// source is the plan's provenance, in the words the dial-decision event carries.
func (p poolLegPlan) source() string {
	s := fmt.Sprintf("pool plan from standby group :%d", p.port)
	if p.dupOf != 0 {
		s += fmt.Sprintf(" (duplicate of the route :%d already holds; allowed by pool.allow_duplicate_route)", p.dupOf)
	}
	return s
}

// hopPathSig identifies a route by its transport ID sequence.
func hopPathSig(hops []routing.Hop) string {
	if len(hops) == 0 {
		return ""
	}
	ids := make([]string, 0, len(hops))
	for _, h := range hops {
		ids = append(ids, h.TpID.String())
	}
	return strings.Join(ids, ">")
}

// rankPoolPlans sorts by measured latency, then throughput prior. No sample (0) sorts last.
func rankPoolPlans(plans []poolLegPlan) {
	sort.SliceStable(plans, func(i, j int) bool { return lessPoolPlan(plans[i], plans[j]) })
}

// lessPoolPlan is that ordering, shared with the pool arbiter.
func lessPoolPlan(a, b poolLegPlan) bool {
	la, lb := a.latencyMS, b.latencyMS
	switch {
	case la > 0 && lb <= 0:
		return true
	case la <= 0 && lb > 0:
		return false
	case la != lb:
		return la < lb
	}
	return a.throughputBps > b.throughputBps
}

// throughputPrior is the observed peak of the first hop, else the discovery entry's value,
// else 0.
func throughputPrior(tp *transport.ManagedTransport) float64 {
	if tp == nil {
		return 0
	}
	if bps := tp.GetThroughputBps(); bps > 0 {
		return bps
	}
	return tp.Entry.ThroughputBps
}

// standbyPoolPlans ranks routes of this app's standby siblings to the same exit, skipping
// held first hops and short paths. r.mx is not held while taking rg locks.
func (r *router) standbyPoolPlans(desc routing.RouteDescriptor, minHops uint16) []poolLegPlan {
	log := r.scopedLog(desc.SrcPort())
	r.mx.Lock()
	target := r.rgsNs[desc]
	var siblings []*NoiseRouteGroup
	for d, nrg := range r.rgsNs {
		if nrg == nil || nrg.rg == nil || d == desc {
			continue
		}
		if d.SrcPK() == desc.SrcPK() && d.SrcPort() == desc.SrcPort() {
			siblings = append(siblings, nrg)
		}
	}
	r.mx.Unlock()
	if target == nil || target.rg == nil || len(siblings) == 0 {
		return nil
	}

	app := target.rg.AppName()
	held := make(map[uuid.UUID]struct{})
	target.rg.mu.Lock()
	for _, lg := range target.rg.legs {
		tp := lg.tp
		if tp != nil {
			held[tp.Entry.ID] = struct{}{}
		}
	}
	target.rg.mu.Unlock()

	plans := make([]poolLegPlan, 0, len(siblings))
	for _, nrg := range siblings {
		rg := nrg.rg
		if rg.AppName() != app || rg.TunnelRole() != tunnelRoleStandby {
			continue
		}
		// A standby tunnel is a single-leg group: legs[0] IS its route.
		rg.mu.Lock()
		var tp *transport.ManagedTransport
		if len(rg.legs) > 0 {
			tp = rg.legs[0].tp
		}
		rg.mu.Unlock()
		if tp == nil {
			continue
		}
		fwd := rg.legHopsFor(tp.Entry.ID)
		if len(fwd) == 0 {
			continue
		}
		if minHops > 0 && len(fwd) < int(minHops) {
			continue
		}
		if _, dup := held[fwd[0].TpID]; dup {
			continue
		}
		if !poolPlanAdmitted(log, rg.desc.DstPort(), fwd, tp) {
			continue
		}
		plans = append(plans, poolLegPlan{
			fwd:           fwd,
			rev:           reverseHops(fwd),
			firstTp:       fwd[0].TpID,
			port:          rg.desc.DstPort(),
			latencyMS:     rg.legBandLatencyMs(tp),
			throughputBps: throughputPrior(tp),
		})
	}
	rankPoolPlans(plans)
	return distinctRoutePlans(plans, target.rg.knBool(routersettings.PoolAllowDuplicateRoute))
}

// distinctRoutePlans drops repeated hop paths, keeping the best ranked, unless
// pool.allow_duplicate_route. Call it after ranking.
func distinctRoutePlans(plans []poolLegPlan, allowDup bool) []poolLegPlan {
	seen := make(map[string]routing.Port, len(plans))
	out := plans[:0]
	for _, p := range plans {
		sig := hopPathSig(p.fwd)
		keeper, dup := seen[sig]
		if !dup {
			seen[sig] = p.port
			out = append(out, p)
			continue
		}
		if !allowDup {
			continue
		}
		p.dupOf = keeper
		out = append(out, p)
	}
	return out
}

// seedPoolPlans puts the ranked standby plans into the warm-route pool and returns how many.
// It is idempotent.
func (r *router) seedPoolPlans(desc routing.RouteDescriptor, minHops uint16) int {
	plans := r.standbyPoolPlans(desc, minHops)
	if seedCap := poolPlanSeedCap(); len(plans) > seedCap {
		plans = plans[:seedCap]
	}
	for i := range plans {
		r.warmRoutes.putSourced(desc.SrcPK(), minHops, plans[i].fwd, plans[i].rev, plans[i].source())
	}
	return len(plans)
}

// GrowMuxFromPool adds up to legs mux legs to the tunnel dialed from localPort, from standby
// plans first, then the route-finder. It returns the number added.
func (r *router) GrowMuxFromPool(localPort routing.Port, legs, minHops int) (int, error) {
	return r.growMuxFromPool(localPort, legs, minHops, nil)
}

// growMuxFromPool is GrowMuxFromPool with extra excluded first hops, applied to its own plan
// selection.
func (r *router) growMuxFromPool(localPort routing.Port, legs, minHops int, exclude []uuid.UUID) (int, error) {
	if legs <= 0 {
		legs = 1
	}
	desc, nrg, ok := r.tunnelGroupByLocalPort(localPort)
	if !ok {
		return 0, fmt.Errorf("no active route group dialed from port %d", localPort)
	}
	if nrg.rg.mux == nil {
		return 0, errors.New("route group does not have mux enabled")
	}

	keyMinHops := r.conf.MinHops
	if minHops > 0 {
		keyMinHops = uint16(minHops) //nolint:gosec // G115: a hop floor is a small positive int
	}
	log := r.scopedLog(desc.SrcPort())
	seeded := r.seedPoolPlans(desc, keyMinHops)

	lPK := desc.DstPK() // this visor (the tunnel's entry point)
	rPK := desc.SrcPK() // the exit

	added := 0
	for added < legs {
		excludeIDs, excludeRemoteIDs, excludePKs := r.groupExcludes(nrg, lPK, rPK)
		excludeIDs = append(excludeIDs, exclude...)
		fwd, rev, source, hit := r.warmRoutes.bestPlanSourced(rPK, keyMinHops, excludeIDs, excludeRemoteIDs, excludePKs)
		if !hit {
			break
		}
		if !nrg.rg.legHopsMatch(fwd) {
			// Another length than the group's legs (leg.hops_match): rule its
			// first hop out and ask the pool again.
			exclude = append(exclude, fwd[0].TpID)
			continue
		}
		if err := r.AddMuxRouteByHops(desc, fwd, rev); err != nil {
			// The plan was stale, so drop the bucket and let the route-finder finish.
			log.Debugf("GrowMuxFromPool: %s failed to attach: %v", planSource(source), err)
			r.warmRoutes.invalidate(rPK)
			break
		}
		added++
		nrg.rg.noteMuxEvent(MuxEvent{
			Event: MuxEventDialDecision, By: MuxByLocal, LegIndex: -1, Legs: nrg.rg.legCount(),
			TpID:   fwd[0].TpID,
			Reason: planSource(source) + "; grown without a route-finder call",
		})
	}

	if added < legs {
		// Grow whatever the pool did not cover through the route-finder.
		current := nrg.rg.legCount()
		n, err := r.GrowMuxRoute(desc, current+(legs-added), minHops)
		added += n
		if err != nil && added == 0 {
			return 0, err
		}
	}

	log.Infof("GrowMuxFromPool: added %d of %d requested leg(s) to the tunnel on port %d (%d standby plan(s) seeded)",
		added, legs, localPort, seeded)
	return added, nil
}

// planSource renders a warm-pool plan's provenance for a log line or an event
// reason, naming the route-finder when the plan carries no label.
func planSource(source string) string {
	if source == "" {
		return "warm-pool plan (route-finder discovered)"
	}
	return source
}

// tunnelGroupByLocalPort finds the group dialed from localPort. It tries DstPort first,
// since SrcPort is shared by all tunnels of a client.
func (r *router) tunnelGroupByLocalPort(localPort routing.Port) (routing.RouteDescriptor, *NoiseRouteGroup, bool) {
	r.mx.Lock()
	defer r.mx.Unlock()
	for desc, nrg := range r.rgsNs {
		if nrg == nil || nrg.rg == nil {
			continue
		}
		if desc.DstPort() == localPort {
			return desc, nrg, true
		}
	}
	for desc, nrg := range r.rgsNs {
		if nrg == nil || nrg.rg == nil {
			continue
		}
		if desc.SrcPort() == localPort {
			return desc, nrg, true
		}
	}
	return routing.RouteDescriptor{}, nil, false
}

// groupExcludes gathers the transports and intermediates an aux plan must avoid, as
// addOneAuxLeg builds them.
func (r *router) groupExcludes(nrg *NoiseRouteGroup, lPK, rPK cipher.PubKey) (excludeIDs, excludeRemoteIDs []uuid.UUID, excludePKs []cipher.PubKey) {
	excludePKs = intermediatesOfRouteGroup(nrg, lPK, rPK)
	excludePKs = appendUniquePKs(excludePKs, r.sameLANExcludedPKs())
	nrg.rg.mu.Lock()
	excludeIDs = make([]uuid.UUID, 0, len(nrg.rg.legs))
	for _, lg := range nrg.rg.legs {
		tp := lg.tp
		if tp != nil {
			excludeIDs = append(excludeIDs, tp.Entry.ID)
		}
	}
	nrg.rg.mu.Unlock()
	excludeRemoteIDs = nrg.rg.remoteLegTransportIDs()
	return excludeIDs, excludeRemoteIDs, excludePKs
}
