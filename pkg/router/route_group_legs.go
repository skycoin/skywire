// Package router pkg/router/route_group_legs.go c2-net-routing
package router

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/policy/preset"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// SetLegChangeHook attaches a leg-change callback, set once by the dialing side from
// saveRouteGroupRules. Accept-side groups run no policies.
func (rg *RouteGroup) SetLegChangeHook(hook LegChangeHook, info DialInfo) {
	rg.mu.Lock()
	rg.legChangeHook = hook
	rg.legChangeInfo = info
	rg.mu.Unlock()
}

// SetRotation attaches the rotation hook, add callbacks and tick interval. Calling it
// after startOffServiceLoops is racy. A nil applyAddForward disables forward widening.
func (rg *RouteGroup) SetRotation(hook RotationHook, applyAdd, applyAddForward func(excludeHops []string), interval time.Duration) {
	rg.mu.Lock()
	rg.rotationHook = hook
	rg.rotationApplyAdd = applyAdd
	rg.rotationApplyAddForward = applyAddForward
	rg.rotationInterval = interval
	// With a promoting engine, new aux legs start in warm standby and are admitted one per
	// tick. Set it on an existing mux, else handleHandshake applies it.
	promoting := interval > 0 && hook != nil
	rg.standbyNewLegs = promoting
	if promoting && rg.mux != nil {
		rg.mux.SetStandbyNewLegs(true)
		rg.mux.SetStandbyFillsFloor(true)
	}
	rg.mu.Unlock()
	// startOffServiceLoops ran before SetRotation, so start the rotation loop here. It watches
	// the same close channels, so a racing Close() just ends it.
	if interval > 0 && hook != nil {
		go rg.servicePacketLoop("rotation", interval, rg.rotationServiceFn, rg.rotateNow)
	}
}

// SetSelfHeal sets the callback that redials aux legs when the live degree drops below
// target. A target of 0 or 1 disables self-heal.
func (rg *RouteGroup) SetSelfHeal(applyAdd func(excludeHops []string), target int) {
	target = rg.selfHealDegree(target)
	rg.mu.Lock()
	rg.selfHealAdd = applyAdd
	rg.selfHealTarget = target
	rg.mu.Unlock()
}

// selfHealDegree clamps a leg count. A standby tunnel holds one leg, and an active tunnel
// of an app with its own standby pool is capped at the adaptive active cap.
func (rg *RouteGroup) selfHealDegree(target int) int {
	if target > 1 && !rg.poolWideningAllowed() {
		return 1
	}
	if c := preset.AdaptCap(); target > c && appReportsTunnelRoles(rg.AppName()) {
		return c
	}
	return target
}

// setSelfHealTarget updates only the self-heal degree. The rotation loop calls it each tick
// so a runtime mux retune re-caps the target (see SelfHealTargeter).
func (rg *RouteGroup) setSelfHealTarget(target int) {
	target = rg.selfHealDegree(target)
	rg.mu.Lock()
	rg.selfHealTarget = target
	rg.mu.Unlock()
}

// aliveLegCount returns the number of live legs (non-nil, unclosed
// transports). Caller must NOT hold rg.mu.
func (rg *RouteGroup) aliveLegCount() int {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	n := 0
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp != nil && !tp.Closed() {
			n++
		}
	}
	return n
}

// signalRotate runs the rotation on_tick now, after a leg death, so a standby is promoted
// at once. Non-blocking, and a no-op without rotation.
func (rg *RouteGroup) signalRotate() {
	select {
	case rg.rotateNow <- struct{}{}:
	default:
	}
}

// healReplaceSoleLeg dials one replacement for a black-holing sole route, even with
// target 1. healInFlight bounds it, and the black-hole prune retires the old leg.
func (rg *RouteGroup) healReplaceSoleLeg() {
	rg.mu.Lock()
	add := rg.selfHealAdd
	rg.mu.Unlock()
	if add == nil || rg.isClosed() {
		return
	}
	if !rg.healInFlight.CompareAndSwap(false, true) {
		return // a heal is already dialing
	}
	defer rg.healInFlight.Store(false)
	if rg.logger != nil {
		rg.logger.Info("sole-leg black-hole: dialing a replacement route")
	}
	add(nil) // one setup-node dial; appends one fresh leg on success
}

// topUpBelowTarget retries one add per leg-liveness tick, never concurrent with a heal, so
// a group that found no path earlier does not stay short until the next drop.
func (rg *RouteGroup) topUpBelowTarget() {
	rg.mu.Lock()
	add := rg.selfHealAdd
	target := rg.selfHealTarget
	rg.mu.Unlock()
	if add == nil || target <= 1 || rg.isClosed() || !rg.poolWideningAllowed() || rg.poolOwnsRefill() {
		return
	}
	if rg.aliveLegCount() >= target {
		return
	}
	if !rg.healInFlight.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer rg.healInFlight.Store(false)
		if rg.logger != nil {
			rg.logger.WithField("alive", rg.aliveLegCount()).
				WithField("target", target).
				Debug("Mux self-heal: below target, retrying one replacement leg")
		}
		add(nil)
	}()
}

func (rg *RouteGroup) maybeSelfHeal() {
	rg.mu.Lock()
	add := rg.selfHealAdd
	target := rg.selfHealTarget
	rg.mu.Unlock()
	// A standby tunnel stays single-leg, since a second chain to the exit would carry nothing
	// (pool_arbiter.go). A group with no role is unaffected.
	if !rg.poolWideningAllowed() {
		return
	}
	if add == nil || target <= 1 || rg.isClosed() {
		return
	}
	// A pool that can spare a tunnel replaces the leg on the arbiter's next
	// tick with a chain it has measured. A dial here would pick one blind.
	if rg.poolOwnsRefill() {
		return
	}
	if rg.aliveLegCount() >= target {
		return
	}
	if !rg.healInFlight.CompareAndSwap(false, true) {
		return // a replacement is already dialing
	}
	go func() {
		defer rg.healInFlight.Store(false)
		// Add until the target is met, but stop after selfHealNoProgressLimit adds with no growth,
		// since disjoint paths are exhausted and retries would hammer the setup node.
		noProgress := 0
		for attempt := 0; attempt < target+1; attempt++ {
			before := rg.aliveLegCount()
			if rg.isClosed() || before >= target {
				return
			}
			if rg.logger != nil {
				rg.logger.WithField("alive", before).
					WithField("target", target).
					Debug("Mux self-heal: dialing replacement leg to restore degree")
			}
			add(nil)
			if rg.aliveLegCount() > before {
				noProgress = 0
				continue
			}
			noProgress++
			if noProgress >= selfHealNoProgressLimit {
				if rg.logger != nil {
					rg.logger.WithField("alive", rg.aliveLegCount()).
						WithField("target", target).
						Debug("Mux self-heal: no disjoint path available right now; settling at current degree")
				}
				return
			}
		}
	}()
}

// snapshotLegs builds []LegInfo from rg.legs for the policy script. Caller holds rg.mu.
func (rg *RouteGroup) snapshotLegs() []LegInfo {
	// Intermediates of the primary forward path, a best-effort ExcludeHops hint since aux legs'
	// hops are not recorded. Empty for a direct route.
	var sharedHops []string
	if len(rg.forwardHops) > 1 {
		sharedHops = make([]string, 0, len(rg.forwardHops)-1)
		for _, h := range rg.forwardHops[:len(rg.forwardHops)-1] {
			sharedHops = append(sharedHops, h.To.String())
		}
	}

	// The flip state is per group. It says whether direct or multihop legs carry the download,
	// since the flip controller can swap them. False for non-directional groups.
	var flipped bool
	if rg.mux != nil {
		_, flipped = rg.mux.dirState()
	}

	legs := make([]LegInfo, 0, len(rg.legs))
	for i, lg := range rg.legs {
		tp := lg.tp
		l := LegInfo{Index: i, Alive: false}
		if tp != nil {
			l.Kind = string(tp.Entry.Type)
			l.TransportID = tp.Entry.ID.String()
			l.Alive = !tp.Closed()
			// Prefer end-to-end latency for eviction, falling back to transport RTT until the first pong.
			if e2e := rg.legEndToEndLatencyMs(tp.Entry.ID); e2e > 0 {
				l.LatencyMs = int(e2e)
			} else if stats := tp.GetLatencyStats(); stats.Avg > 0 {
				l.LatencyMs = int(stats.Avg)
			}
			if bw := tp.GetBandwidth(); bw != nil {
				l.SentBytes = bw.SentBytes
				l.RecvBytes = bw.RecvBytes
			}
			if rg.mux != nil {
				l.Retransmits = rg.mux.retransmitsAt(i)
				l.Standby = rg.mux.isLegStandby(i)
				// True only for the direct 1-hop leg of a directional group. Always false for symmetric
				// mux, so the reverse-active floor does nothing there.
				l.Direct = rg.mux.legIsDirectTp(tp)
				l.Flipped = flipped
			}
			l.Hops = sharedHops
		}
		legs = append(legs, l)
	}
	// Drop latency EWMA entries for departed transports to bound the map. Caller holds rg.mu,
	// and the lock order is rg.mu then legLivenessMu.
	rg.legLivenessMu.Lock()
	if len(rg.legE2ELatency) > len(rg.legs) {
		live := make(map[uuid.UUID]struct{}, len(rg.legs))
		for _, lg := range rg.legs {
			tp := lg.tp
			if tp != nil {
				live[tp.Entry.ID] = struct{}{}
			}
		}
		for id := range rg.legE2ELatency {
			if _, ok := live[id]; !ok {
				delete(rg.legE2ELatency, id)
				delete(rg.legOWD, id)
				delete(rg.legRTTWin, id)
			}
		}
	}
	rg.legLivenessMu.Unlock()
	return legs
}

// legEndToEndLatencyMs returns the leg's EWMA end-to-end RTT in ms, 0 if none yet.
// It takes legLivenessMu, so rg.mu may be held.
func (rg *RouteGroup) legEndToEndLatencyMs(tpID uuid.UUID) float64 {
	rg.legLivenessMu.Lock()
	defer rg.legLivenessMu.Unlock()
	return rg.legE2ELatency[tpID]
}

// legBandLatencyMs returns the end-to-end EWMA, else first-hop RTT, else 0, so legs without
// a pong still count toward bandMinLegs.
func (rg *RouteGroup) legBandLatencyMs(tp *transport.ManagedTransport) float64 {
	if tp == nil {
		return 0
	}
	if e2e := rg.legEndToEndLatencyMs(tp.Entry.ID); e2e > 0 {
		return e2e
	}
	if stats := tp.GetLatencyStats(); stats.Avg > 0 {
		return stats.Avg
	}
	return 0
}

// legBandMinLatencyMs returns the min sample over legRTTMinWindow, which excludes queuing
// delay. With no sample it falls back to legBandLatencyMs and windowed is false.
func (rg *RouteGroup) legBandMinLatencyMs(tp *transport.ManagedTransport) (ms float64, windowed bool) {
	if tp == nil {
		return 0, false
	}
	rg.legLivenessMu.Lock()
	minMs := rg.legRTTWin[tp.Entry.ID].minMs(time.Now())
	rg.legLivenessMu.Unlock()
	if minMs > 0 {
		return minMs, true
	}
	return rg.legBandLatencyMs(tp), false
}

// bandStatLabel names the statistic a band decision used, for the leg event's reason.
func bandStatLabel(ms float64, windowed bool) string {
	if windowed {
		return fmt.Sprintf("min-RTT %.0f ms over %s", ms, legRTTMinWindow)
	}
	return fmt.Sprintf("%.0f ms", ms)
}

// fireLegChange calls the OnLegChange hook and applies its DistributionConfig. Must not be
// called holding rg.mu, since applyDistribution takes it.
func (rg *RouteGroup) fireLegChange(event string, legIdx int) {
	hook := rg.legChangeHook
	info := rg.legChangeInfo
	if hook == nil {
		return
	}
	rg.mu.Lock()
	legs := rg.snapshotLegs()
	rg.mu.Unlock()
	change := LegChange{Event: event, LegIndex: legIdx}
	cfg := hook.OnLegChange(info, legs, change)
	if cfg.Mode == DistributionUnset {
		return
	}
	if rg.logger != nil {
		rg.logger.
			WithField("event", event).
			WithField("leg_index", legIdx).
			WithField("new_distribution", cfg.Mode.String()).
			Debug("Routing policy on_leg_change reconfigured distribution.")
	}
	rg.applyDistribution(cfg)
}

// applyDistribution sets the transport selector from a DistributionConfig. No-op without a
// mux or if Mode is DistributionUnset, and idempotent.
func (rg *RouteGroup) applyDistribution(cfg DistributionConfig) {
	if cfg.Mode == DistributionUnset {
		return
	}
	if rg.mux == nil || rg.mux.tpSelector == nil {
		// A distribution means nothing on a single leg (no CapMux or failed mux loop). Log it so
		// operators can find the reason.
		if rg.logger != nil {
			rg.logger.
				WithField("distribution", cfg.Mode.String()).
				Debug("Route group distribution skipped: not mux-enabled (single leg).")
		}
		return
	}
	var wm WeightMode
	switch cfg.Mode {
	case DistributionRoundRobin:
		wm = WeightModeEqual
	case DistributionAuto:
		// "auto" means ECF. Latency weighting over-fills a low-bandwidth leg and stalls the no-skip
		// reorder frontier. WeightModeAuto is still available explicitly.
		wm = WeightModeECF
	case DistributionWeighted:
		wm = WeightModeExplicit
		rg.mux.tpSelector.SetExplicitWeights(cfg.Weights)
	case DistributionSizeThreshold:
		wm = WeightModeSizeThreshold
		rg.mux.tpSelector.SetSizeThreshold(cfg.SizeThreshold)
	case DistributionSticky5Tuple:
		wm = WeightModeSticky5Tuple
	case DistributionLatencyAdaptive:
		wm = WeightModeLatencyAdaptive
	case DistributionCapacity:
		wm = WeightModeCapacity
	case DistributionECF:
		wm = WeightModeECF
	case DistributionOTIAS:
		wm = WeightModeOTIAS
	case DistributionSTMS:
		wm = WeightModeSTMS
	case DistributionDSCPPriority:
		wm = WeightModeDSCPPriority
		rg.mux.tpSelector.SetDSCPThreshold(cfg.DSCPThreshold)
	default:
		return
	}
	rg.mu.Lock()
	rg.mux.tpSelector.SetMode(wm)
	rg.mux.tpSelector.Rebuild(rg.legs)
	legs := len(rg.legs)
	rg.mu.Unlock()
	// Weighted mode pads missing weights with 1 and ignores extras, so warn on a mismatch.
	if rg.logger != nil && cfg.Mode == DistributionWeighted && len(cfg.Weights) != legs {
		rg.logger.
			WithField("weights_len", len(cfg.Weights)).
			WithField("legs", legs).
			Warn("Routing policy weighted distribution: weight count != leg count. " +
				"Missing weights default to 1; trailing weights are ignored.")
	}
	if rg.logger != nil {
		entry := rg.logger.
			WithField("distribution", cfg.Mode.String()).
			WithField("legs", legs)
		if cfg.Mode == DistributionWeighted {
			entry = entry.WithField("weights", cfg.Weights)
		}
		if cfg.Mode == DistributionSizeThreshold {
			entry = entry.WithField("size_threshold", cfg.SizeThreshold)
		}
		entry.Debug("Route group distribution applied.")
	}
}

// nextTransport picks a transport and rule (payload nil for control or retx) and returns
// the leg's mux record, nil without mux. Not thread-safe, caller holds rg.mu.
func (rg *RouteGroup) nextTransport(payload []byte) (*transport.ManagedTransport, routing.Rule, *muxLeg, error) {
	if len(rg.legs) == 0 {
		return nil, nil, nil, ErrNoTransports
	}
	if rg.legs[0].fwd == nil {
		return nil, nil, nil, ErrNoRules
	}

	if rg.mux != nil && len(rg.legs) > 1 {
		tp, rule, idx, err := rg.mux.selectTransport(rg.legs, payload)
		return tp, rule, rg.mux.legAt(idx), err
	}

	if rg.legs[0].tp == nil {
		return nil, nil, nil, ErrBadTransport
	}
	return rg.legs[0].tp, rg.legs[0].fwd, rg.muxLegLocked(0), nil
}

// muxLegLocked returns the mux record of leg idx, nil without a mux or a
// record. Caller holds rg.mu, which is what ties idx to the leg.
func (rg *RouteGroup) muxLegLocked(idx int) *muxLeg {
	if rg.mux == nil {
		return nil
	}
	return rg.mux.legAt(idx)
}

// nextFastestTransport picks the lowest-latency live leg for retransmits. A forward-confined
// direction retransmits on its confined leg, or the peer's no-skip frontier waits.
func (rg *RouteGroup) nextFastestTransport() (*transport.ManagedTransport, routing.Rule, *muxLeg, error) {
	if len(rg.legs) == 0 {
		return nil, nil, nil, ErrNoTransports
	}
	if rg.legs[0].fwd == nil {
		return nil, nil, nil, ErrNoRules
	}
	if rg.mux != nil && len(rg.legs) > 1 {
		if directional, wantDirect, dstPK, srcPK := rg.mux.dirConfig(); directional && rg.mux.forwardSender() {
			if tp, rule, idx, ok := rg.mux.selectConfinedForward(rg.legs, wantDirect, dstPK, srcPK); ok {
				return tp, rule, rg.mux.legAt(idx), nil
			}
		}
		tp, rule, idx, err := rg.mux.selectFastestTransport(rg.legs)
		return tp, rule, rg.mux.legAt(idx), err
	}
	if rg.legs[0].tp == nil {
		return nil, nil, nil, ErrBadTransport
	}
	return rg.legs[0].tp, rg.legs[0].fwd, rg.muxLegLocked(0), nil
}

// nextRetxTransport is nextFastestTransport for the RETRANSMIT path: the same
// pick, minus the leg the sequence was last sent on. Caller holds rg.mu.
func (rg *RouteGroup) nextRetxTransport(avoid uuid.UUID) (*transport.ManagedTransport, routing.Rule, *muxLeg, error) {
	if avoid == uuid.Nil || rg.mux == nil || len(rg.legs) < 2 {
		return rg.nextFastestTransport()
	}
	if rg.legs[0].fwd == nil {
		return nil, nil, nil, ErrNoRules
	}
	// Directional confinement pins the forward direction to one leg by design;
	// a retransmit must not break out of it.
	if directional, wantDirect, dstPK, srcPK := rg.mux.dirConfig(); directional && rg.mux.forwardSender() {
		if tp, rule, idx, ok := rg.mux.selectConfinedForward(rg.legs, wantDirect, dstPK, srcPK); ok {
			return tp, rule, rg.mux.legAt(idx), nil
		}
	}
	tp, rule, idx, err := rg.mux.selectRetxTransport(rg.legs, avoid)
	return tp, rule, rg.mux.legAt(idx), err
}

// nextRetxTransportUntried prefers a ready leg not in tried (latest last). If all were
// tried, untried is false and it avoids only the latest. Caller holds rg.mu.
func (rg *RouteGroup) nextRetxTransportUntried(tried []uuid.UUID) (tp *transport.ManagedTransport, rule routing.Rule, leg *muxLeg, untried bool, err error) {
	if len(tried) > 1 && rg.mux != nil && len(rg.legs) > 2 {
		if directional, _, _, _ := rg.mux.dirConfig(); !directional || !rg.mux.forwardSender() {
			if idx := rg.mux.retxLegAvoiding(rg.legs, tried); idx >= 0 {
				return rg.legs[idx].tp, rg.legs[idx].fwd, rg.mux.legAt(idx), true, nil
			}
		}
	}
	last := uuid.Nil
	if len(tried) > 0 {
		last = tried[len(tried)-1]
	}
	tp, rule, leg, err = rg.nextRetxTransport(last)
	return tp, rule, leg, len(tried) <= 1, err
}

// dropLegs removes legs by transport ID, never the last one, sending CloseLegRetired and
// keeping the shared transport open. It closes it for peers without CapLegState.
func (rg *RouteGroup) dropLegs(want []uuid.UUID) {
	const reason = "policy rotation: on_tick asked to drop this leg"
	rg.mu.Lock()
	aliveCount := 0
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp != nil && !tp.Closed() {
			aliveCount++
		}
	}
	dropped := make([]int, 0, len(want))
	ids := make([]uuid.UUID, 0, len(want))
	canRetire := rg.mux != nil && rg.mux.legStateEnabled
	for _, id := range want {
		idx := rg.legIndexLocked(id)
		if idx < 0 {
			continue
		}
		tp := rg.legs[idx].tp
		if tp.Closed() || slices.Contains(ids, id) {
			continue
		}
		if aliveCount <= 1 {
			break
		}
		rg.noteLegEvent(MuxEventLegDropped, reason, MuxByPolicy,
			idx, len(rg.legs), tp, rg.legHopsLocked(tp.Entry.ID))
		aliveCount--
		dropped = append(dropped, idx)
		ids = append(ids, tp.Entry.ID)
		if canRetire && rg.legs[idx].fwd != nil {
			rg.retireLegOnPeer(tp, rg.legs[idx].fwd)
		} else {
			_ = tp.Close() //nolint:errcheck
		}
	}
	rg.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	rg.pruneDeadLegs(ids, reason, "dropped")
	if rg.logger != nil {
		rg.logger.
			WithField("dropped_indices", dropped).
			Debug("Rotation hook dropped legs.")
	}
}

// retireLegOnPeer tells the far endpoint to drop one leg and keep the group.
// It writes off the caller's goroutine, which may hold rg.mu.
func (rg *RouteGroup) retireLegOnPeer(tp *transport.ManagedTransport, fwd routing.Rule) {
	retire := routing.MakeClosePacket(fwd.NextRouteID(), routing.CloseLegRetired)
	keyID := fwd.KeyRouteID()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), closeRoutineTimeout)
		defer cancel()
		if err := rg.writePacket(ctx, tp, retire, keyID); err != nil && rg.logger != nil {
			rg.logger.WithError(err).Debugf("leg-retire signal to remote failed for tp %s", tp.Entry.ID)
		}
	}()
}

// soleLegBlackHoled reports a sole active leg that sent past the floor but got no payload
// back. The caller applies the hysteresis and the dial.
func soleLegBlackHoled(activeCnt int, sent, payload uint64) bool {
	return activeCnt == 1 && sent > uint64(routersettings.LegSoleBlackHoleSentFloor.Bytes()) && payload == 0 //nolint:gosec
}

// stalledLegAction parks only when gapStuck, since an idle leg looks stalled. It removes
// only in adaptive mode with a healthy frontier, so no in-flight data is orphaned.
func stalledLegAction(manual, gapStuck bool) legStallAction {
	switch {
	case gapStuck:
		return legStallPark
	case manual:
		return legStallIgnore // pinned set, healthy frontier: nothing to act on
	default:
		return legStallRemove
	}
}

func selectDataStalledLegs(legs []legRecvDelta, gapStuck bool) []uuid.UUID {
	return selectDataStalledLegsWith(nil, legs, gapStuck)
}

// selectDataStalledLegsWith is selectDataStalledLegs resolved against one route
// group's knob view; the pure form above reads the visor-wide values.
func selectDataStalledLegsWith(kn *routersettings.View, legs []legRecvDelta, gapStuck bool) []uuid.UUID {
	var agg, top uint64
	active := 0
	for _, l := range legs {
		agg += l.delta
		if l.standby {
			continue
		}
		active++
		if l.delta > top {
			top = l.delta
		}
	}
	// Need the group to be moving data, at least two active legs (never risk the
	// last one on a heuristic), and a real leader to measure the laggards against.
	if agg == 0 || active < 2 || top == 0 {
		return nil
	}
	// With a stuck frontier, shed legs below top/16. With a healthy one, shed only below
	// top/64 of a clearly moving leader, a pure black hole.
	var threshold uint64
	if gapStuck {
		threshold = top / 16
	} else {
		if top < uint64(kn.Bytes(routersettings.LegBlackHoleMinTopBytes)) { //nolint:gosec
			return nil
		}
		threshold = top / 64
	}
	var dead []uuid.UUID
	for _, l := range legs {
		if l.standby || l.delta > threshold {
			continue
		}
		dead = append(dead, l.id)
	}
	// Keep at least one active leg even if several trickle at once.
	if drop := len(dead); drop > 0 && active-drop < 1 {
		dead = dead[:active-1]
	}
	return dead
}

// fastClusterAnchor returns the latency whose [anchor, demoteRatio*anchor] window holds the
// most legs, fastest on ties. A median would favor slow-skewed sets.
func fastClusterAnchor(known []float64, demoteRatio float64) float64 {
	anchor, bestCount := 0.0, -1
	for _, a := range known {
		if a <= 0 {
			continue
		}
		cnt := 0
		for _, l := range known {
			if l >= a && l <= a*demoteRatio {
				cnt++
			}
		}
		if cnt > bestCount {
			bestCount, anchor = cnt, a
		}
	}
	return anchor
}

// partitionLatencyBand picks legs to demote outside the fast-cluster band, in all modes,
// and promotes only in manualMode. Never demotes the primary or last active leg.
func partitionLatencyBand(legs []bandLeg, manualMode, tight bool) (demote, promote []int) {
	return partitionLatencyBandWith(nil, legs, manualMode, tight)
}

// partitionLatencyBandWith is partitionLatencyBand resolved against one route
// group's knob view; the pure form above reads the visor-wide values.
func partitionLatencyBandWith(kn *routersettings.View, legs []bandLeg, manualMode, tight bool) (demote, promote []int) {
	demoteRatio, admitRatio := kn.Ratio(routersettings.BandDemoteRatio), kn.Ratio(routersettings.BandAdmitRatio)
	if tight {
		demoteRatio, admitRatio = kn.Ratio(routersettings.BandDemoteRatioTight), kn.Ratio(routersettings.BandAdmitRatioTight)
	}
	known := make([]float64, 0, len(legs))
	for _, l := range legs {
		if l.latMs > 0 {
			known = append(known, l.latMs)
		}
	}
	if len(known) < kn.Int(routersettings.BandMinLegs) {
		return nil, nil
	}
	slices.Sort(known)
	anchor := fastClusterAnchor(known, demoteRatio)
	if anchor <= 0 {
		return nil, nil
	}
	demoteHi := demoteRatio * anchor // slower than this → high-side stall demote
	admitHi := admitRatio * anchor   // re-admit only within this tighter band

	// Demote a slow active leg only if it also delivers little, since bulk data queues ahead of
	// the pong. The gate is off when idle (maxDelta==0).
	var maxDelta uint64
	for _, l := range legs {
		if !l.standby && l.recvDelta > maxDelta {
			maxDelta = l.recvDelta
		}
	}

	active := 0
	for _, l := range legs {
		if !l.standby {
			active++
		}
	}

	for _, l := range legs {
		if l.latMs <= 0 {
			continue // unknown latency — leave the leg's state untouched
		}
		inBand := l.latMs >= anchor && l.latMs <= demoteHi
		// Under load, spare a busy (>= goodputGateFrac of the best) active leg from
		// latency demotion — its latency is self-queuing, not route quality.
		busy := maxDelta > 0 && float64(l.recvDelta) >= kn.Ratio(routersettings.BandGoodputGateFrac)*float64(maxDelta)
		switch {
		case !l.standby && !l.primary && active > 1 && !inBand && !busy:
			demote = append(demote, l.idx)
			active-- // never demote below one active leg
		case manualMode && l.standby && l.latMs >= anchor && l.latMs <= admitHi:
			promote = append(promote, l.idx)
			active++
		}
	}
	return demote, promote
}

// pickPrimaryReelection names the fastest in-band active leg to replace an out-of-band
// primary (else ok=false), anchored on the fast cluster, not the median.
func pickPrimaryReelection(legs []bandLeg, tight bool) (newPrimaryIdx int, ok bool) {
	return pickPrimaryReelectionWith(nil, legs, tight)
}

// pickPrimaryReelectionWith is pickPrimaryReelection resolved against one route
// group's knob view; the pure form above reads the visor-wide values.
func pickPrimaryReelectionWith(kn *routersettings.View, legs []bandLeg, tight bool) (newPrimaryIdx int, ok bool) {
	demoteRatio, admitRatio := kn.Ratio(routersettings.BandDemoteRatio), kn.Ratio(routersettings.BandAdmitRatio)
	if tight {
		demoteRatio, admitRatio = kn.Ratio(routersettings.BandDemoteRatioTight), kn.Ratio(routersettings.BandAdmitRatioTight)
	}
	known := make([]float64, 0, len(legs))
	var primary *bandLeg
	for i := range legs {
		if legs[i].primary {
			primary = &legs[i]
		}
		if legs[i].latMs > 0 {
			known = append(known, legs[i].latMs)
		}
	}
	if primary == nil || primary.latMs <= 0 || len(known) < kn.Int(routersettings.BandMinLegs) {
		return 0, false
	}
	slices.Sort(known)
	anchor := fastClusterAnchor(known, demoteRatio)
	if anchor <= 0 {
		return 0, false
	}
	// Is the primary itself outside the fast-cluster band?
	if primary.latMs >= anchor && primary.latMs <= demoteRatio*anchor {
		return 0, false // primary is in the fast band — leave it
	}
	// Find the best (lowest-latency) in-band ACTIVE non-primary replacement.
	admitHi := admitRatio * anchor
	bestIdx, bestLat := -1, 0.0
	for i := range legs {
		l := legs[i]
		if l.primary || l.standby || l.latMs <= 0 {
			continue
		}
		if l.latMs < anchor || l.latMs > admitHi {
			continue // candidate must itself be in the fast band
		}
		if bestIdx == -1 || l.latMs < bestLat {
			bestIdx, bestLat = l.idx, l.latMs
		}
	}
	if bestIdx == -1 {
		return 0, false
	}
	return bestIdx, true
}

// reelectPrimary swaps the leg at newIdx into slot 0 with its mux state, without tearing
// down the session. Caller must not hold rg.mu.
func (rg *RouteGroup) reelectPrimary(id uuid.UUID) {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	newIdx := rg.legIndexLocked(id)
	if newIdx <= 0 || rg.mux.isLegStandby(newIdx) {
		return
	}
	rg.legs[0], rg.legs[newIdx] = rg.legs[newIdx], rg.legs[0]
	rg.mux.swapLegs(0, newIdx)
	// forwardHops records the PRIMARY leg's path (used for self-heal shared-hop
	// exclusion and mux info); re-point it at the new primary's stored hops.
	if hops := rg.legs[0].hops; len(hops) > 0 {
		rg.forwardHops = hops
	}
	rg.logger.Infof("latency-band: re-elected leg %d into the primary slot (old primary was an out-of-band outlier)", newIdx)
	rg.noteLegEvent(MuxEventPrimaryRehome,
		fmt.Sprintf("latency band: leg %d re-elected, old primary was an out-of-band outlier", newIdx),
		MuxByAdaptive, 0, len(rg.legs), rg.legs[0].tp, rg.legHopsLocked(tpEntryID(rg.legs[0].tp)))
}

// foldLegDelaySample adds a SACK send-to-ack delay (ms) to the leg's shared-bottleneck
// window (RFC 8382, bottleneck.go). The mux rate-limits it to one per SBDSampleInterval.
func (rg *RouteGroup) foldLegDelaySample(tpID uuid.UUID, ms float64) {
	if tpID == uuid.Nil || ms <= 0 || rg.isClosed() {
		return
	}
	// sbd.enabled off stops the SAMPLING as well as the rulings — the explicit
	// switch that replaces faking it with an unreachable sbd.min_samples.
	if !rg.knBool(routersettings.SBDEnabled) {
		return
	}
	rg.legLivenessMu.Lock()
	if rg.legOWD == nil {
		rg.legOWD = make(map[uuid.UUID]*sbdWindow)
	}
	w := rg.legOWD[tpID]
	if w == nil {
		w = newSBDWindow()
		rg.legOWD[tpID] = w
	}
	w.push(ms)
	rg.legLivenessMu.Unlock()
}

func (rg *RouteGroup) enforceBottleneckGroups(recvDeltas map[uuid.UUID]uint64) {
	if rg.isClosed() || rg.mux == nil || !rg.knBool(routersettings.SBDEnabled) {
		return
	}
	if rg.honorsMirrorActiveSet() {
		return // acceptor: the active set is the initiator's mirror, not ours to size
	}
	rg.mu.Lock()
	tpsCopy := legTransports(rg.legs)
	shown := rg.legIDsLocked()
	standbyAt := make([]bool, len(tpsCopy))
	for i := range tpsCopy {
		standbyAt[i] = rg.mux.isLegStandby(i)
	}
	rg.mu.Unlock()

	// Use send-side SACKed bytes, as the delay samples come from that side. On a download the
	// receive side would rule on samples it never took.
	sendRate := sbdAggRate(rg.sbdSendDeltas(tpsCopy))

	// Judge any park still on trial before ruling again, so a vindicated leg is back and its
	// pair exempt for this tick.
	rg.evaluateSBDTrials(sendRate, tpsCopy)

	if len(tpsCopy) < 2 {
		rg.mux.SetLegGroups(nil) // fewer than two legs — nothing to group
		return
	}

	// No traffic means no queue, so no ruling and no grouping. The floor is checked first
	// because grouping itself changes weights.
	floor := float64(SBDMinEvidenceRate())
	if sendRate < floor {
		rg.mux.SetLegGroups(nil)
		return
	}

	// Per-leg OWD summary statistics from the moving windows (legLivenessMu).
	stats := make([]sbdStats, len(tpsCopy))
	rg.legLivenessMu.Lock()
	for i, tp := range tpsCopy {
		if tp == nil {
			continue
		}
		if w := rg.legOWD[tp.Entry.ID]; w != nil {
			stats[i] = computeSBDStats(w.samples())
		}
	}
	rg.legLivenessMu.Unlock()

	// Veto pairs a failed park trial proved independent, for their backoff window.
	groups := groupLegsBySBDExcept(stats, func(i, j int) bool {
		if tpsCopy[i] == nil || tpsCopy[j] == nil {
			return false
		}
		return rg.sbdSuppressed(tpsCopy[i].Entry.ID, tpsCopy[j].Entry.ID)
	})

	// Grouping gives all weight to one leg per group, which is in effect a park, so send it to
	// the mux only when demotion is on.
	if SBDDemote() {
		rg.setLegGroupsFor(shown, groups)
	} else {
		rg.mux.SetLegGroups(nil)
	}

	// Distinct-group admission: park any redundant co-bottlenecked active legs.
	legs := make([]bottleneckLeg, 0, len(tpsCopy))
	for i, tp := range tpsCopy {
		if tp == nil || tp.Closed() {
			continue
		}
		legs = append(legs, bottleneckLeg{
			idx:     i,
			group:   groups[i],
			standby: standbyAt[i],
			primary: i == 0,
			goodput: recvDeltas[tp.Entry.ID],
			latMs:   rg.legBandLatencyMs(tp),
		})
	}
	demote := pickBottleneckDemotions(legs)
	// The floor is checked against the legs as they are now, by identity.
	kept := rg.keepReverseFloor(legIDsAt(shown, demote), recvDeltas)
	demote = slices.DeleteFunc(demote, func(i int) bool { return !slices.Contains(kept, shown[i]) })
	if len(demote) == 0 {
		return
	}

	// Demotion is off by default, so only record, once per leg pair per SBDBackoff window.
	// Enable with `route settings --sbd-demote true` on both ends.
	if !SBDDemote() {
		for _, idx := range demote {
			var tp *transport.ManagedTransport
			if idx < len(tpsCopy) {
				tp = tpsCopy[idx]
			}
			keeper := sbdGroupKeeper(legs, demote, idx)
			if !rg.sbdRulingDue(sbdLegID(tpsCopy, idx), sbdLegID(tpsCopy, keeper)) {
				continue
			}
			reason := sbdRulingReason(idx, keeper, groups, stats, sendRate, floor)
			rg.logger.Debugf("%s", reason)
			rg.noteLegEvent(MuxEventSBDRuling, reason, MuxByAdaptive, idx, len(tpsCopy), tp, nil)
		}
		return
	}

	// The evidence floor was met above, so this park is judged against a real pre-park rate.
	// A park decided at idle could never be reverted.
	for _, shownIdx := range demote {
		id := shown[shownIdx]
		idx, tp, ok := rg.setLegStandbyByID(id, true)
		if !ok {
			continue // pruned or made primary since the ruling
		}
		rg.logger.Infof("shared-bottleneck: parking leg %d to warm standby on TRIAL (co-bottlenecked with a kept active leg in group %d — one pipe, not two; striping it adds only reorder cost). Aggregate goodput now %.0f B/s; if it falls more than %.0f%% within %v the park is undone",
			idx, groups[shownIdx], sendRate, SBDTrialLoss()*100, SBDTrialWindow())
		// The ruling is provisional: record the pre-park aggregate rate and the
		// active leg this one was judged redundant against (see sbd_trial.go).
		rg.beginSBDTrial(id, sbdLegID(tpsCopy, sbdGroupKeeper(legs, demote, shownIdx)), sendRate)
		rg.noteLegEvent(MuxEventLegParked, "shared bottleneck: co-bottlenecked with a kept active leg (one pipe, not two) — on trial until the aggregate goodput is re-read", MuxByAdaptive, idx, rg.legCount(), tp, nil)
		// Hold the park so the latency band, later in this same tick, cannot
		// re-admit the leg on the spot.
		rg.noteAdaptivePark(id, "shared bottleneck: co-bottlenecked with a kept active leg (one pipe, not two)")
		// Mirror the park so the bulk-sending peer stops striping across this leg.
		rg.sendLegStateByID(id, true)
	}
}

// enforceLatencyBand demotes or promotes legs by their min end-to-end latency. A demoted
// leg gets no send weight but keeps its rules as a warm standby.
func (rg *RouteGroup) enforceLatencyBand(recvDeltas map[uuid.UUID]uint64) {
	if rg.isClosed() || rg.mux == nil {
		return
	}
	if rg.honorsMirrorActiveSet() {
		return // acceptor: honor the initiator's mirrored active set; do not re-admit
	}
	rg.mu.Lock()
	manual := !rg.standbyNewLegs
	// Capacity mode stripes one ordered stream, so it needs a tighter band or the no-skip
	// frontier stalls. ECF and failover use the wider one.
	tight := rg.mux.distributionMode() == WeightModeCapacity
	legs, shown := rg.bandLegsLocked(recvDeltas)
	rg.mu.Unlock()

	// Re-elect an outlier primary before the band pass, since the primary is never demoted.
	// The swap changes leg indices, so rebuild the list.
	if newPrimary, ok := pickPrimaryReelectionWith(rg.knobs(), legs, tight); ok {
		rg.reelectPrimary(shown[newPrimary])
		rg.mu.Lock()
		legs, shown = rg.bandLegsLocked(recvDeltas)
		rg.mu.Unlock()
	}

	// The partition speaks in indices of the snapshot above. Every decision
	// leaves here as a transport ID.
	demoteIdx, promoteIdx := partitionLatencyBandWith(rg.knobs(), legs, manual, tight)
	demote := rg.keepReverseFloor(legIDsAt(shown, demoteIdx), recvDeltas)
	promote := legIDsAt(shown, promoteIdx)
	// Per-leg diagnostics: the rendered statistic each decision was taken on, so
	// the log line and the leg event name the number AND what it is.
	statOf := make(map[uuid.UUID]string, len(legs))
	for _, l := range legs {
		statOf[shown[l.idx]] = bandStatLabel(l.latMs, l.windowed)
	}
	if len(demote) > 0 || len(promote) > 0 {
		mode := "adaptive"
		if manual {
			mode = "manual"
		}
		band := "wide"
		if tight {
			band = "tight"
		}
		rg.logger.Infof("latency-band[%s/%s]: %d active legs, demote=%v promote=%v", mode, band, len(legs), demote, promote)
	}
	for _, id := range demote {
		idx, bandTp, ok := rg.setLegStandbyByID(id, true)
		if !ok {
			continue // pruned or made primary since the band was read
		}
		rg.logger.Infof("latency-band: parking leg %d to warm standby (%s out-of-band, keeping the active stripe set homogeneous)", idx, statOf[id])
		reason := fmt.Sprintf("latency band: %s is out of the active set's band", statOf[id])
		rg.noteLegEvent(MuxEventLegParked, reason, MuxByAdaptive, idx, rg.legCount(), bandTp, nil)
		rg.noteAdaptivePark(id, reason)
		// Mirror to the remote so the bulk sender stops striping across this leg
		// (CapLegState) — the native park is otherwise send-side-only here.
		rg.sendLegStateByID(id, true)
	}
	for _, id := range promote {
		// Promote through the hysteresis, or a leg another controller just parked flaps each tick.
		if !rg.promoteLegAdaptive(id, fmt.Sprintf("latency band: %s back within the active set's band", statOf[id])) {
			continue
		}
		rg.logger.Infof("latency-band: re-admitting leg on %s to active (%s back within band)", id, statOf[id])
	}
	if len(demote) > 0 || len(promote) > 0 {
		rg.mu.Lock()
		if rg.mux != nil {
			rg.mux.rebuildWeights(rg.legs)
		}
		rg.mu.Unlock()
	}
}

// bandLegsLocked reads the latency band's inputs for every live leg, and the
// transport ID of each leg index they were read at. Caller holds rg.mu.
func (rg *RouteGroup) bandLegsLocked(recvDeltas map[uuid.UUID]uint64) ([]bandLeg, []uuid.UUID) {
	legs := make([]bandLeg, 0, len(rg.legs))
	for i, lg := range rg.legs {
		tp := lg.tp
		if tp == nil || tp.Closed() {
			continue
		}
		latMs, windowed := rg.legBandMinLatencyMs(tp)
		legs = append(legs, bandLeg{
			idx:       i,
			latMs:     latMs,
			windowed:  windowed,
			standby:   rg.mux.isLegStandby(i),
			primary:   i == 0,
			recvDelta: recvDeltas[tp.Entry.ID],
		})
	}
	return legs, rg.legIDsLocked()
}

// keepReverseFloor keeps the best download leg out of demote, or the peer sprays onto
// standby legs and wedges. Flip-aware. Stalled-leg parking is deliberately unguarded.
func (rg *RouteGroup) keepReverseFloor(demote []uuid.UUID, recvDeltas map[uuid.UUID]uint64) []uuid.UUID {
	if len(demote) == 0 || rg.mux == nil {
		return demote
	}
	directional, flipped := rg.mux.dirState()
	if !directional {
		return demote
	}
	// One lock for the legs, their standby state and the demote list's indices.
	rg.mu.Lock()
	var activeDL []legGoodput
	for i, lg := range rg.legs {
		tp := lg.tp
		if tp == nil || tp.Closed() || rg.mux.isLegStandby(i) {
			continue
		}
		if rg.mux.legIsDirectTp(tp) != flipped { // not a download-class leg
			continue
		}
		activeDL = append(activeDL, legGoodput{idx: i, gp: recvDeltas[tp.Entry.ID]})
	}
	demoteSet := make(map[int]bool, len(demote))
	for _, id := range demote {
		if i := rg.legIndexLocked(id); i >= 0 {
			demoteSet[i] = true
		}
	}
	rescue := reverseFloorRescue(activeDL, demoteSet)
	var rescueID uuid.UUID
	if rescue >= 0 {
		rescueID = tpEntryID(rg.legs[rescue].tp)
	}
	rg.mu.Unlock()
	if rescue < 0 {
		return demote // floor already met, or no active download leg is being parked
	}
	out := make([]uuid.UUID, 0, len(demote))
	for _, id := range demote {
		if id != rescueID {
			out = append(out, id)
		}
	}
	rg.logger.Infof("reverse-floor: keeping active download leg %d active (parking it would strand reverse_active=0; the bulk sender needs an active reverse set to confine to, else it sprays download across standby)", rescue)
	return out
}

// reverseFloorRescue returns the index of the best-goodput download leg to keep active,
// or -1 if one already survives or none is being demoted.
func reverseFloorRescue(activeDL []legGoodput, demoteSet map[int]bool) int {
	survivors := 0
	bestIdx, bestGP := -1, uint64(0)
	for _, l := range activeDL {
		if !demoteSet[l.idx] {
			survivors++
			continue
		}
		if bestIdx < 0 || l.gp > bestGP {
			bestIdx, bestGP = l.idx, l.gp
		}
	}
	if survivors >= 1 {
		return -1
	}
	return bestIdx
}

// demoteStalledLegs parks legs to warm standby (manual mode). They still receive, so
// assigned sequences drain. The primary is never parked.
func (rg *RouteGroup) demoteStalledLegs(deadIDs []uuid.UUID) {
	deadSet := make(map[uuid.UUID]struct{}, len(deadIDs))
	for _, id := range deadIDs {
		deadSet[id] = struct{}{}
	}
	if rg.honorsMirrorActiveSet() {
		// The acceptor mirrors the initiator's active set. A park here would be echoed back and
		// override it, so only report the stall.
		rg.reportStalledLegs(deadSet)
		return
	}
	const reason = "data progress stalled with an open reorder gap (parked to standby, rules kept)"
	parked := false
	for _, id := range deadIDs {
		// The primary anchor is never parked, and a leg pruned since is skipped.
		idx, tp, ok := rg.setLegStandbyByID(id, true)
		if !ok {
			continue
		}
		parked = true
		rg.noteLegEvent(MuxEventLegParked, reason, MuxByAdaptive, idx, rg.legCount(), tp, rg.legHopsFor(id))
		// Hold this park too: a stalled leg that is otherwise in-band must not be
		// re-admitted by the latency band on the very next tick.
		rg.noteAdaptivePark(id, reason)
		// Mirror to the remote so it also stops sending on the dead leg
		// (CapLegState); the native park is otherwise send-side-only here.
		rg.sendLegStateByID(id, true)
	}
	if parked {
		rg.mu.Lock()
		if rg.mux != nil {
			rg.mux.rebuildWeights(rg.legs)
		}
		rg.mu.Unlock()
	}
}

// reportStalledLegs records a MuxEventLegStalled per stalled leg without acting, for the
// side that honors the peer's active set.
func (rg *RouteGroup) reportStalledLegs(deadSet map[uuid.UUID]struct{}) {
	if rg.mux == nil {
		return
	}
	gap := rg.mux.gapAge()
	rg.mu.Lock()
	defer rg.mu.Unlock()
	reported := 0
	for i, lg := range rg.legs {
		tp := lg.tp
		if i == 0 || tp == nil {
			continue // the primary anchor is never parked anyway
		}
		if _, dead := deadSet[tp.Entry.ID]; !dead {
			continue
		}
		rg.noteLegEvent(MuxEventLegStalled,
			fmt.Sprintf("data progress stalled with an open reorder gap (age %v) — acceptor honors the initiator's mirrored active set, so the leg is reported, not parked", gap),
			MuxByAdaptive, i, len(rg.legs), tp, rg.legHopsLocked(tp.Entry.ID))
		reported++
	}
	if reported > 0 {
		rg.logger.Infof("leg-dataprogress: NOT parking %d stalled leg(s) — this side honors the initiator's mirrored active set (reorder gap age %v); recorded as leg_stalled",
			reported, gap)
	}
}

func (rg *RouteGroup) pruneLivenessDeadLegs(deadIDs []uuid.UUID) {
	rg.pruneDeadLegs(deadIDs,
		fmt.Sprintf("liveness: no echo for %d probes (transport stays up)", rg.knInt(routersettings.LegPongMissThreshold)),
		"liveness-dead")
}

// pruneDeadLegs drops legs by transport ID and their rules, returning the count. It never
// drops the last leg. Callers that know it is gone close the group instead.
func (rg *RouteGroup) pruneDeadLegs(deadIDs []uuid.UUID, reason, hookEvent string) int {
	peerIDs := rg.peerFirstHopsOf(deadIDs)
	n := rg.removeLegsByID(deadIDs, reason, hookEvent)
	if n > 0 {
		rg.tellPeerLegsGone(peerIDs)
		rg.signalRotate()
		rg.maybeSelfHeal()
	}
	return n
}

// removeLegsByID is pruneDeadLegs without the rotation wake and the self-heal
// top-up, for a caller that removed the leg on purpose.
func (rg *RouteGroup) removeLegsByID(deadIDs []uuid.UUID, reason, hookEvent string) int {
	deadSet := make(map[uuid.UUID]struct{}, len(deadIDs))
	for _, id := range deadIDs {
		deadSet[id] = struct{}{}
	}

	rg.mu.Lock()
	if len(rg.legs) <= 1 {
		rg.mu.Unlock()
		return 0
	}
	alive := make([]groupLeg, 0, len(rg.legs))
	var deadRuleIDs []routing.RouteID
	var droppedIdx []int
	remaining := len(rg.legs)
	for i, lg := range rg.legs {
		tp := lg.tp
		dead := false
		if tp != nil {
			_, dead = deadSet[tp.Entry.ID]
		}
		if dead && remaining > 1 {
			if lg.fwd != nil {
				deadRuleIDs = append(deadRuleIDs, lg.fwd.KeyRouteID())
			}
			if lg.rvs != nil {
				deadRuleIDs = append(deadRuleIDs, lg.rvs.KeyRouteID())
			}
			if tp != nil {
				rg.logger.Infof("pruning leg %v: %s", tp.Entry.ID, reason)
			}
			rg.noteLegEvent(MuxEventLegRemoved, reason, MuxByAdaptive, i, remaining-1, tp, lg.hops)
			if i == 0 {
				rg.noteMuxEvent(MuxEvent{Event: MuxEventPrimaryRehome, By: MuxByAdaptive, LegIndex: 0,
					Legs: remaining - 1, Reason: "primary leg failed " + reason})
			}
			rg.forgetLeg(tpEntryID(tp))
			droppedIdx = append(droppedIdx, i)
			remaining--
			continue
		}
		alive = append(alive, lg)
	}
	if len(droppedIdx) == 0 {
		rg.mu.Unlock()
		return 0
	}
	if len(deadRuleIDs) > 0 {
		rg.rt.DelRules(deadRuleIDs)
	}
	rg.legs = alive
	if rg.mux != nil {
		rg.compactMuxLocked(droppedIdx...)
	}
	rg.mu.Unlock()

	for _, idx := range droppedIdx {
		rg.fireLegChange(hookEvent, idx)
	}
	// Pruned legs get no more SACKs, so resend their in-flight data on a surviving leg now.
	rg.resendHeldOn(deadIDs, "prune")
	return len(droppedIdx)
}

// soleLegExcludeHopsLocked returns the primary path's intermediates to steer a replacement
// dial off them, a best-effort hint. Caller holds rg.mu.
func (rg *RouteGroup) soleLegExcludeHopsLocked() []string {
	if len(rg.forwardHops) <= 1 {
		return nil
	}
	excl := make([]string, 0, len(rg.forwardHops)-1)
	for _, h := range rg.forwardHops[:len(rg.forwardHops)-1] {
		excl = append(excl, h.To.String())
	}
	return excl
}

// healSoleBlackHoledLeg dials a disjoint replacement and prunes the dead leg only once it
// is live, since maybeSelfHeal skips target<=1. Otherwise it retries later.
func (rg *RouteGroup) healSoleBlackHoledLeg(deadID uuid.UUID) {
	rg.mu.Lock()
	add := rg.selfHealAdd
	excl := rg.soleLegExcludeHopsLocked()
	rg.mu.Unlock()
	if add == nil || rg.isClosed() {
		return
	}
	if !rg.healInFlight.CompareAndSwap(false, true) {
		return // a replacement is already dialing
	}
	go func() {
		defer rg.healInFlight.Store(false)
		before := rg.aliveLegCount()
		add(excl) // dials one disjoint replacement leg (blocks ~one setup dial)
		if rg.isClosed() {
			return
		}
		if rg.aliveLegCount() > before {
			// Replacement is live; now it is safe to drop the black-holing leg.
			rg.pruneLivenessDeadLegs([]uuid.UUID{deadID})
		} else if rg.logger != nil {
			rg.logger.Debug("sole-leg heal: no disjoint replacement available; keeping current leg for now")
		}
	}()
}

// pruneDeadTransports removes closed transports and their rules. Caller holds rg.mu.
// It returns the original leg indexes so the caller can fire OnLegChange after unlocking.
func (rg *RouteGroup) pruneDeadTransports() []int {
	if len(rg.legs) <= 1 {
		return nil // Don't prune the last transport
	}

	alive := make([]groupLeg, 0, len(rg.legs))
	var deadRuleIDs []routing.RouteID
	var droppedIdx []int

	for i, lg := range rg.legs {
		tp := lg.tp
		if tp != nil && !tp.Closed() {
			alive = append(alive, lg)
		} else {
			if lg.fwd != nil {
				deadRuleIDs = append(deadRuleIDs, lg.fwd.KeyRouteID())
			}
			if lg.rvs != nil {
				deadRuleIDs = append(deadRuleIDs, lg.rvs.KeyRouteID())
			}
			reason := "transport closed"
			if tp == nil {
				reason = "leg has no transport"
			} else {
				rg.logger.Infof("Pruning dead mux transport %v", tp.Entry.ID)
			}
			rg.noteLegEvent(MuxEventLegRemoved, reason, MuxByLocal, i, len(rg.legs)-len(droppedIdx)-1, tp, lg.hops)
			if i == 0 {
				rg.noteMuxEvent(MuxEvent{Event: MuxEventPrimaryRehome, By: MuxByLocal, LegIndex: 0,
					Legs: len(rg.legs) - len(droppedIdx) - 1, Reason: "primary leg's " + reason})
			}
			rg.forgetLeg(tpEntryID(tp))
			droppedIdx = append(droppedIdx, i)
		}
	}

	if len(alive) == len(rg.legs) {
		return nil // Nothing was pruned
	}

	// Clean up dead rules from routing table
	if len(deadRuleIDs) > 0 {
		rg.rt.DelRules(deadRuleIDs)
	}

	rg.legs = alive

	// Compact the per-leg arrays with the legs, using the pre-compaction indices.
	if rg.mux != nil {
		rg.compactMuxLocked(droppedIdx...)
	}

	rg.logger.Infof("Pruned dead transports: %d alive, %d removed", len(alive), len(droppedIdx))
	return droppedIdx
}

// pruneLegByConsumeRule retires one consume rule (routing.CloseLegRetired) and its leg.
// False means last leg or not found, so the caller closes the whole group.
func (rg *RouteGroup) pruneLegByConsumeRule(routeID routing.RouteID) bool {
	rg.mu.Lock()
	for j, rv := range rg.rvsOnly {
		if rv == nil || rv.KeyRouteID() != routeID {
			continue
		}
		rg.rvsOnly = append(rg.rvsOnly[:j], rg.rvsOnly[j+1:]...)
		rg.rt.DelRules([]routing.RouteID{routeID})
		rg.logger.Infof("Retired remote reverse-only rule %d; %d legs remain", routeID, len(rg.legs))
		rg.mu.Unlock()
		return true
	}
	// The floor is the leg count. A forward-only leg is still a leg.
	idx := rg.legByConsumeRuleLocked(routeID)
	if idx < 0 || len(rg.legs) <= 1 {
		rg.mu.Unlock()
		return false // unknown rule, or the last leg: the caller does a full close
	}

	lg := rg.legs[idx]
	deadRuleIDs := []routing.RouteID{lg.rvs.KeyRouteID()}
	if lg.fwd != nil {
		deadRuleIDs = append(deadRuleIDs, lg.fwd.KeyRouteID())
	}
	retiredTp := lg.tp
	rg.legs = append(rg.legs[:idx], rg.legs[idx+1:]...)
	rg.forgetLeg(tpEntryID(retiredTp))
	rg.noteLegEvent(MuxEventLegRemoved, "peer retired the leg (close: leg-retired)", MuxByRemote,
		idx, len(rg.legs), retiredTp, lg.hops)
	if idx == 0 {
		rg.noteMuxEvent(MuxEvent{Event: MuxEventPrimaryRehome, By: MuxByRemote, LegIndex: 0, Legs: len(rg.legs),
			Reason: "peer retired the primary leg"})
	}

	rg.rt.DelRules(deadRuleIDs)
	if rg.mux != nil {
		rg.compactMuxLocked(idx)
		rg.mux.rebuildWeights(rg.legs)
	}
	rg.logger.Infof("Retired remote mux leg %d (consume rule %d); %d legs remain", idx, routeID, len(rg.legs))
	rg.mu.Unlock()

	rg.fireLegChange("retired-remote", idx)
	return true
}

// selfHealNoProgressLimit is how many fruitless dials in a row stop a heal. It is a
// backoff, not a cap, since topUpBelowTarget and later events retry.
const selfHealNoProgressLimit = 4

// legRecvDelta is one active-or-standby leg's rg-scoped recv progress over a
// data-progress interval.
type legRecvDelta struct {
	id      uuid.UUID
	delta   uint64
	standby bool
}

// legStallAction is what the receive-side data-progress detector does with the
// legs selectDataStalledLegs flagged.
type legStallAction int

// bandLeg is one leg's latency-band input. latMs <=0 means unmeasured, index 0 is never
// demoted, and recvDelta is recent delivered bytes for the goodput gate.
type bandLeg struct {
	idx   int
	latMs float64
	// windowed means latMs is the min over legRTTMinWindow, not one sample. Diagnostic only.
	windowed  bool
	standby   bool
	primary   bool
	recvDelta uint64
}

// legGoodput pairs a leg index with its recv-goodput delta, for reverse-floor
// rescue ranking.
type legGoodput struct {
	idx int
	gp  uint64
}

// resendHeldOn resends in-flight data last sent on tps over a carrying leg, after legs are
// demoted, dropped or pruned. No-op without a mux.
func (rg *RouteGroup) resendHeldOn(tps []uuid.UUID, why string) {
	if rg.mux == nil || len(tps) == 0 {
		return
	}
	seqs := rg.mux.heldRetxSeqsOnTps(tps)
	if len(seqs) == 0 {
		return
	}
	rg.mux.retxReqFlush.Add(uint64(len(seqs)))
	if err := rg.resendSeqs(seqs); err != nil {
		rg.logger.WithError(err).Debugf("%s retx flush: no live leg to resend on", why)
	}
}

// resetLegLiveness clears the leg's miss tally. Transport IDs repeat per relay, so a
// regrown leg would be pruned at once. rg.mu may be held.
func (rg *RouteGroup) resetLegLiveness(id uuid.UUID) {
	if id == uuid.Nil {
		return
	}
	rg.legLivenessMu.Lock()
	delete(rg.legMissed, id)
	delete(rg.legPongSeen, id)
	rg.legLivenessMu.Unlock()
}
