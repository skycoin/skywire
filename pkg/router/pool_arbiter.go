// Package router pkg/router/pool_arbiter.go c2-net-routing
//
// Standby pool arbiter. Standby tunnels stay single-leg, and a loaded or compose_idle active
// tunnel takes one as a mux leg, with hysteresis. Stream promotion wins.
package router

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// tunnelRoleActive labels a tunnel carrying streams. Only these may widen or take a pool
// leg.
const tunnelRoleActive = "active"

// poolArbiterInterval is how often the arbiter looks at groups. Every decision is gated by
// knobs.
const poolArbiterInterval = time.Second

// poolTakenLeg is one leg an active group took from the standby pool, kept so
// the release can name where the leg came from and how it arrived.
type poolTakenLeg struct {
	tpID uuid.UUID
	from routing.Port
	how  string
	at   time.Time
}

// roleReportingApps records apps that label tunnels, so their role-less group reads as label
// not yet arrived, not as free to widen.
var (
	roleReportingMu   sync.RWMutex
	roleReportingApps = map[string]struct{}{}
)

// noteRoleReportingApp records that app labels its tunnels. Called from
// SetTunnelRole, so the registry needs no configuration and no app-name list.
func noteRoleReportingApp(app string) {
	if app == "" {
		return
	}
	roleReportingMu.RLock()
	_, ok := roleReportingApps[app]
	roleReportingMu.RUnlock()
	if ok {
		return
	}
	roleReportingMu.Lock()
	roleReportingApps[app] = struct{}{}
	roleReportingMu.Unlock()
}

// appReportsTunnelRoles reports whether app has ever labeled a tunnel.
func appReportsTunnelRoles(app string) bool {
	if app == "" {
		return false
	}
	roleReportingMu.RLock()
	defer roleReportingMu.RUnlock()
	_, ok := roleReportingApps[app]
	return ok
}

// standbyTunnel reports whether the DIALING app labels this route group a
// standby tunnel — held open and measured, carrying no streams.
func (rg *RouteGroup) standbyTunnel() bool { return rg.TunnelRole() == tunnelRoleStandby }

// tunnelRoleUnknown reports a role-reporting app's group with no role yet, treated as
// standby since that guess costs less.
func (rg *RouteGroup) tunnelRoleUnknown() bool {
	return rg.TunnelRole() == "" && appReportsTunnelRoles(rg.AppName())
}

// poolWideningAllowed is false for standby and not-yet-labeled groups. Apps that never
// report roles are unaffected.
func (rg *RouteGroup) poolWideningAllowed() bool {
	return !rg.standbyTunnel() && !rg.tunnelRoleUnknown()
}

// poolOwnsRefill reports whether a missing leg of this group should come from
// the standby pool, which holds measured chains, and not from a fresh dial.
func (rg *RouteGroup) poolOwnsRefill() bool {
	if rg.mux == nil || rg.TunnelRole() != tunnelRoleActive {
		return false
	}
	return int(rg.poolStandbys.Load()) > rg.mux.knInt(routersettings.PoolMinStandby)
}

// dialMuxTarget clamps a dial's mux width by role, so a pooled tunnel never wires
// SetSelfHeal or establishMuxRoutes above one leg.
func (rg *RouteGroup) dialMuxTarget(target int) int {
	if target > 1 && !rg.poolWideningAllowed() {
		return 1
	}
	// An active group of an app with mux.app_width is capped there, overriding the dial's width.
	if target > 1 && rg.TunnelRole() == tunnelRoleActive {
		if n, ok := muxAppWidthFor(rg.AppName()); ok && n < target {
			target = n
		}
	}
	if target < 1 {
		target = 1
	}
	return target
}

// muxWidthTarget is the leg count the group should hold. Active tunnels get at least
// mux.app_width or pool.active_width. 0 or 1 means no width.
func (rg *RouteGroup) muxWidthTarget() int {
	rg.mu.Lock()
	t := rg.selfHealTarget
	rg.mu.Unlock()
	if rg.TunnelRole() != tunnelRoleActive || rg.mux == nil {
		return t
	}
	want, ok := muxAppWidthFor(rg.AppName())
	if !ok {
		want = rg.mux.knInt(routersettings.PoolActiveWidth)
	}
	if want > t {
		t = want
	}
	return t
}

// poolIdleWidth is the legs an active tunnel holds even idle (pool.compose_idle), so a cut
// leg has a spare. It is 0 when off or not covered.
func (rg *RouteGroup) poolIdleWidth() int {
	if rg.mux == nil || rg.TunnelRole() != tunnelRoleActive || !rg.knBool(routersettings.PoolComposeIdle) {
		return 0
	}
	w := rg.mux.knInt(routersettings.PoolActiveWidth)
	if n, ok := muxAppWidthFor(rg.AppName()); ok && n > w {
		w = n
	}
	if t := rg.muxWidthTarget(); w > t {
		w = t
	}
	return w
}

// poolMovedBytes is the group's wire bytes both ways, for the load sample.
func (rg *RouteGroup) poolMovedBytes() uint64 {
	if rg.mux == nil {
		return 0
	}
	var n uint64
	for _, l := range rg.mux.snapshotLegs() {
		n += l.SentBytes + l.RecvBytes
	}
	return n
}

// poolLoadSignal is true on the forward fan-out latch, or a transfer above
// pool.load_min_bps for unidir.fanout_engage. The floor excludes keepalives.
func (rg *RouteGroup) poolLoadSignal(now time.Time) (string, bool) {
	if rg.mux == nil {
		return "", false
	}
	engage := rg.mux.knDur(routersettings.UnidirFanoutEngage)
	sustained := rg.noteLoadSample(rg.poolMovedBytes(), now, float64(rg.mux.knInt(routersettings.PoolLoadMinBps)), engage)

	reason := ""
	switch {
	case rg.mux.forwardFanoutActive():
		reason = "forward_fanout latched: the upload has more demand than its confined leg"
	case sustained:
		reason = fmt.Sprintf("the group has been carrying at %d B/s or better for %v (reverse-heavy)",
			rg.mux.knInt(routersettings.PoolLoadMinBps), engage)
	default:
		return "", false
	}
	rg.mu.Lock()
	rg.poolLoadAt = now
	rg.mu.Unlock()
	return reason, true
}

// noteLoadSample reports whether the rate has stayed at floor bytes/s or better for at least
// engage.
func (rg *RouteGroup) noteLoadSample(moved uint64, now time.Time, floor float64, engage time.Duration) bool {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	// The first sample only sets the baseline, since a lifetime total is not a rate.
	elapsed := now.Sub(rg.poolBytesAt).Seconds()
	first := rg.poolBytesAt.IsZero()
	delta := float64(0)
	if moved > rg.poolBytesMark {
		delta = float64(moved - rg.poolBytesMark)
	}
	busy := !first && elapsed > 0 && delta/elapsed >= floor
	rg.poolBytesMark = moved
	rg.poolBytesAt = now
	switch {
	case !busy:
		rg.poolBusySince = time.Time{}
	case rg.poolBusySince.IsZero():
		rg.poolBusySince = now
	}
	return busy && !rg.poolBusySince.IsZero() && now.Sub(rg.poolBusySince) >= engage
}

// poolCandidate is one pooled tunnel offered to an active group, with the same
// ranking keys pool_legs.go ranks plans by.
type poolCandidate struct {
	rg   *RouteGroup
	plan poolLegPlan
}

// noteHeldFirstHops records every transport rg holds right now in held, which
// is the set a pooled tunnel's first hop is checked against.
func noteHeldFirstHops(rg *RouteGroup, held map[uuid.UUID]struct{}) {
	if rg == nil || held == nil {
		return
	}
	rg.mu.Lock()
	defer rg.mu.Unlock()
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp != nil {
			held[tp.Entry.ID] = struct{}{}
		}
	}
}

// heldFirstHopIDs renders held as the grow dial's exclusion list.
func heldFirstHopIDs(held map[uuid.UUID]struct{}) []uuid.UUID {
	if len(held) == 0 {
		return nil
	}
	out := make([]uuid.UUID, 0, len(held))
	for id := range held {
		out = append(out, id)
	}
	return out
}

// poolCandidates ranks standby siblings, skipping closed, multi-leg and held first hops.
// sibling holds other active tunnels' hops, nil if duplicates are allowed.
func poolCandidates(g *RouteGroup, pool []*RouteGroup, sibling map[uuid.UUID]struct{}) []poolCandidate {
	held := make(map[uuid.UUID]struct{}, len(sibling)+1)
	for id := range sibling {
		held[id] = struct{}{}
	}
	noteHeldFirstHops(g, held)

	out := make([]poolCandidate, 0, len(pool))
	for _, s := range pool {
		if s == nil || s == g || s.isClosed() || !s.standbyTunnel() {
			continue
		}
		s.mu.Lock()
		ok := len(s.legs) == 1 && s.legs[0].tp != nil && !s.legs[0].tp.Closed()
		var first uuid.UUID
		var lat, thr float64
		if ok {
			first = s.legs[0].tp.Entry.ID
			lat = s.legBandLatencyMs(s.legs[0].tp)
			thr = throughputPrior(s.legs[0].tp)
		}
		s.mu.Unlock()
		if !ok {
			continue
		}
		if _, dup := held[first]; dup {
			continue
		}
		fwd := s.legHopsFor(first)
		if !g.legHopsMatch(fwd) {
			continue // a chain of another length would stripe unevenly (leg.hops_match)
		}
		out = append(out, poolCandidate{rg: s, plan: poolLegPlan{
			fwd: fwd, rev: reverseHops(fwd), firstTp: first,
			port: s.desc.DstPort(), latencyMS: lat, throughputBps: thr,
		}})
	}
	sort.SliceStable(out, func(i, j int) bool { return lessPoolPlan(out[i].plan, out[j].plan) })
	return out
}

// poolArbiterStep is one decision for one active group, testable without a router. grow is
// the no-capability fallback and may be nil.
func poolArbiterStep(g *RouteGroup, pool []*RouteGroup, now time.Time, grow func(standby *RouteGroup) error) {
	poolArbiterStepExcluding(g, pool, now, nil, grow)
}

// poolArbiterStepExcluding is poolArbiterStep with the first hops g's ACTIVE
// siblings hold ruled out — see poolCandidates.
func poolArbiterStepExcluding(g *RouteGroup, pool []*RouteGroup, now time.Time,
	sibling map[uuid.UUID]struct{}, grow func(standby *RouteGroup) error) {
	if g == nil || g.mux == nil || g.isClosed() || g.TunnelRole() != tunnelRoleActive {
		return
	}
	reason, loaded := g.poolLoadSignal(now)
	idleWidth := g.poolIdleWidth()
	switch {
	case loaded:
		width := g.muxWidthTarget()
		if width <= 1 || g.aliveLegCount() >= width {
			return
		}
	// Under compose_idle a tunnel below idle width is due a leg, loaded or not.
	case idleWidth > 1 && g.aliveLegCount() < idleWidth:
		reason = fmt.Sprintf("pool.compose_idle: %d of %d legs while idle, so a leg cut fails over on the spare",
			g.aliveLegCount(), idleWidth)
	default:
		g.releasePoolLegs(now, idleWidth)
		return
	}
	if !g.poolTakeDue(now) {
		return
	}
	// Self-heal may be dialing the same missing leg, so let whichever started own the refill.
	if g.healInFlight.Load() {
		return
	}
	cands := poolCandidates(g, pool, sibling)
	if len(cands) == 0 {
		// Nothing takeable, so dial a leg of the group's own length instead.
		g.growAtHopLength(now, reason, grow)
		return
	}
	// Keep pool.min_standby in the pool. If it cannot spare one, dial a fresh leg.
	if len(cands)-1 < g.mux.knInt(routersettings.PoolMinStandby) {
		g.growAtHopLength(now, reason, grow)
		return
	}

	c := cands[0]
	how := "re-homed in place"
	err := rehomeChain(g, c.rg)
	// No capability or no ack leaves both groups intact, so dial the leg on the pool's plan,
	// which every relay forwards.
	if (errors.Is(err, ErrRehomeUnsupported) || errors.Is(err, ErrRehomeNoAck)) && grow != nil {
		how = "dialed on the pool's plan"
		err = grow(c.rg)
	}
	if err != nil {
		g.logger.WithError(err).Debugf("Pool arbiter: could not take the chain of :%d", c.plan.port)
		return
	}
	g.notePoolLegTaken(c, now, reason, how)
}

// poolTakeDue allows one pool leg per group per pool.leg_interval.
func (rg *RouteGroup) poolTakeDue(now time.Time) bool {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	if rg.poolLastTake.IsZero() {
		return true
	}
	return now.Sub(rg.poolLastTake) >= rg.mux.knDur(routersettings.PoolLegInterval)
}

// notePoolLegTaken records the new leg's provenance and fires pool_leg_taken.
func (rg *RouteGroup) notePoolLegTaken(c poolCandidate, now time.Time, reason, how string) {
	rg.mu.Lock()
	rg.poolLastTake = now
	// Drop entries of cut legs first, so mux info and release accounting count only live legs.
	live := rg.poolTaken[:0]
	for _, t := range rg.poolTaken {
		for _, lg := range rg.legs {
			tp := lg.tp
			if tp != nil && !tp.Closed() && tp.Entry.ID == t.tpID {
				live = append(live, t)
				break
			}
		}
	}
	rg.poolTaken = live
	idx := -1
	var tpID uuid.UUID
	for i, lg := range rg.legs {
		tp := lg.tp
		if tp != nil && tp.Entry.ID == c.plan.firstTp {
			idx, tpID = i, tp.Entry.ID
		}
	}
	if idx < 0 && len(rg.legs) > 0 { // the grow fallback dialed its own transport
		idx = len(rg.legs) - 1
		if tp := rg.legs[idx].tp; tp != nil {
			tpID = tp.Entry.ID
		}
	}
	rg.poolTaken = append(rg.poolTaken, poolTakenLeg{tpID: tpID, from: c.plan.port, how: how, at: now})
	legs := len(rg.legs)
	rg.mu.Unlock()

	took := fmt.Sprintf("took standby tunnel :%d as a mux leg", c.plan.port)
	if c.rg == nil {
		took = "dialed a mux leg"
	}
	rg.noteMuxEvent(MuxEvent{
		Event: MuxEventPoolLegTaken, By: MuxByLocal, LegIndex: idx, Legs: legs, TpID: tpID,
		Reason: fmt.Sprintf("%s; %s (%s)", reason, took, how),
	})
}

// releasePoolLegs returns pool legs after pool.leg_release without load, never going below
// keep. keep <= 1 releases all.
func (rg *RouteGroup) releasePoolLegs(now time.Time, keep int) {
	rg.mu.Lock()
	if len(rg.poolTaken) == 0 {
		rg.mu.Unlock()
		return
	}
	idle := now.Sub(rg.poolLoadAt)
	if !rg.poolLoadAt.IsZero() && idle < rg.mux.knDur(routersettings.PoolLegRelease) {
		rg.mu.Unlock()
		return
	}
	taken := rg.poolTaken
	if keep > 1 {
		alive := 0
		for _, lg := range rg.legs {
			tp := lg.tp
			if tp != nil && !tp.Closed() {
				alive++
			}
		}
		n := alive - keep // only the legs above the idle width
		if n <= 0 {
			rg.mu.Unlock()
			return
		}
		if n > len(taken) {
			n = len(taken)
		}
		// Newest first: the oldest takes are the composed width.
		rg.poolTaken = append([]poolTakenLeg(nil), taken[:len(taken)-n]...)
		taken = append([]poolTakenLeg(nil), taken[len(taken)-n:]...)
	} else {
		rg.poolTaken = nil
	}
	rg.mu.Unlock()

	for _, t := range taken {
		rg.releaseLegByTransport(t, fmt.Sprintf(
			"no load for %v; the leg taken from standby :%d is released back to the pool",
			rg.mux.knDur(routersettings.PoolLegRelease), t.from))
	}
}

// releaseLegByTransport returns one pool leg by split, or retires it if the exit cannot
// split.
func (rg *RouteGroup) releaseLegByTransport(t poolTakenLeg, reason string) {
	idx, tp := rg.legByID(t.tpID)
	if tp == nil || rg.releasableLegIndex(t.tpID) < 0 {
		return
	}
	// Split the chain back into the pool with no setup dial. The transport is lost only if the
	// peer cannot split.
	if rg.splitOnRelease() {
		tpID := t.tpID
		firstHop := tp.Remote()
		ns, err := rg.splitLeg(tpID, reason)
		if err == nil {
			// Log the transport kept and whether it is direct, as the re-home success line does.
			peer := rg.farEndPK()
			rg.logger.WithField("first_hop", firstHop.String()).
				WithField("direct", firstHop == peer).
				WithField("tp", tpID.String()).
				Infof("Split leg :%d back into standby group :%d", t.from, ns.desc.SrcPort())
			// Still a pool_leg_released — the group gave the leg back. It just
			// gave it back to the POOL rather than to the transport manager.
			rg.noteMuxEvent(MuxEvent{
				Event: MuxEventPoolLegReleased, By: MuxByLocal, LegIndex: idx, Legs: rg.legCount(), TpID: tpID,
				Reason: reason + fmt.Sprintf("; split back out as standby group :%d, transport kept", ns.desc.SrcPort()),
			})
			return
		}
		rg.logger.WithError(err).Infof(
			"Split of the leg taken from standby :%d is unavailable; retiring the leg instead", t.from)
		if rg.releasableLegIndex(t.tpID) < 0 {
			return
		}
	}
	rg.closeReleasedLeg(t.tpID, reason)
}

// releasableLegIndex finds the live leg on tpID, or -1 if gone or the last live leg.
func (rg *RouteGroup) releasableLegIndex(tpID uuid.UUID) int {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	alive, idx := 0, -1
	for i, lg := range rg.legs {
		tp := lg.tp
		if tp == nil || tp.Closed() {
			continue
		}
		alive++
		if tp.Entry.ID == tpID {
			idx = i
		}
	}
	if alive <= 1 {
		return -1
	}
	return idx
}

// closeReleasedLeg retires a leg without self-heal. The shared transport stays open, unless
// the peer lacks CapLegState.
func (rg *RouteGroup) closeReleasedLeg(tpID uuid.UUID, reason string) {
	rg.mu.Lock()
	idx := rg.legIndexLocked(tpID)
	if idx < 0 || len(rg.legs) <= 1 {
		rg.mu.Unlock()
		return
	}
	tp, fwd := rg.legs[idx].tp, rg.legs[idx].fwd
	rg.noteLegEvent(MuxEventPoolLegReleased, reason, MuxByLocal, idx, len(rg.legs), tp, rg.legHopsLocked(tp.Entry.ID))
	if rg.mux != nil && rg.mux.legStateEnabled && fwd != nil {
		rg.retireLegOnPeer(tp, fwd)
	} else {
		_ = tp.Close() //nolint:errcheck // the prune below drops it either way
	}
	rg.mu.Unlock()
	rg.removeLegsByID([]uuid.UUID{tpID}, reason, "pool-released")
}

// poolLegSource names where leg tpID came from, for `visor state` and the
// status page ("standby :4, re-homed in place"). Empty for an ordinary leg.
func (rg *RouteGroup) poolLegSource(tpID uuid.UUID) string {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	for _, t := range rg.poolTaken {
		if t.tpID == tpID {
			return fmt.Sprintf("standby :%d, %s", t.from, t.how)
		}
	}
	return ""
}

// poolArbiterTick runs one pass, bucketing groups by (app, exit) so each sees only its own
// pool.
func (r *router) poolArbiterTick(now time.Time) {
	r.mx.Lock()
	groups := make([]*RouteGroup, 0, len(r.rgsNs))
	for _, nrg := range r.rgsNs {
		if nrg != nil && nrg.rg != nil {
			groups = append(groups, nrg.rg)
		}
	}
	r.mx.Unlock()

	pools := make(map[shapeSession][]*RouteGroup)
	actives := make(map[shapeSession][]*RouteGroup)
	for _, rg := range groups {
		k := sessionKeyFor(rg)
		switch rg.TunnelRole() {
		case tunnelRoleStandby:
			pools[k] = append(pools[k], rg)
		case tunnelRoleActive:
			actives[k] = append(actives[k], rg)
		}
	}
	for k, active := range actives {
		for _, g := range active {
			g.poolStandbys.Store(int32(len(pools[k]))) //nolint:gosec // a pool is a handful of tunnels
		}
		poolArbiterRound(active, pools[k], now, func(g, s *RouteGroup, exclude []uuid.UUID) error {
			n, err := r.growMuxFromPool(g.desc.DstPort(), 1, 0, exclude)
			if err == nil && n == 0 {
				err = errNoLegGrown
			}
			if err == nil && s != nil {
				s.noteTunnelConsumed(g.desc.DstPort())
			}
			return err
		})
	}
}

// poolArbiterRound is one pass over a session's active tunnels, sharing held first hops so
// two cannot take the same standby (pool.allow_duplicate_route opts out).
func poolArbiterRound(active, pool []*RouteGroup, now time.Time,
	grow func(g, standby *RouteGroup, exclude []uuid.UUID) error) {
	held := make(map[uuid.UUID]struct{})
	for _, g := range active {
		noteHeldFirstHops(g, held)
	}

	// A named mux.shape hands the session to the converger. Under auto the arbiter runs.
	if shapeStep(active, pool, now, grow) != shapeVerdictAuto {
		return
	}
	for _, g := range active {
		if g == nil {
			continue
		}
		sibling := held
		if g.knBool(routersettings.PoolAllowDuplicateRoute) {
			sibling = nil
		}
		var f func(*RouteGroup) error
		if grow != nil {
			f = func(s *RouteGroup) error { return grow(g, s, heldFirstHopIDs(sibling)) }
		}
		poolArbiterStepExcluding(g, pool, now, sibling, f)
		// A take — re-homed or dialed — is on g.legs now, and is a first hop
		// the next active tunnel of this session must not take again.
		noteHeldFirstHops(g, held)
	}
}

// poolArbiterLoop runs on a clock, since an idle group calls no send hooks and must still be
// released.
func (r *router) poolArbiterLoop() {
	t := time.NewTicker(poolArbiterInterval)
	defer t.Stop()
	for {
		select {
		case <-r.done:
			return
		case now := <-t.C:
			r.poolArbiterTick(now)
		}
	}
}

// shedLegsForStandby drops every leg past the first when a tunnel is demoted, since
// multi-leg standbys cost the exit.
func (rg *RouteGroup) shedLegsForStandby() {
	rg.mu.Lock()
	rg.poolTaken = nil
	var extra []uuid.UUID
	alive := 0
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp == nil || tp.Closed() {
			continue
		}
		alive++
		if alive > 1 {
			extra = append(extra, tp.Entry.ID)
		}
	}
	rg.mu.Unlock()
	for _, id := range extra {
		rg.releaseLegByTransport(poolTakenLeg{tpID: id},
			"demoted to standby: a pooled tunnel holds one leg, whatever width it had while active")
	}
}
