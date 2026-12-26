// Package router pkg/router/route_group_services.go c2-net-routing
package router

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/flightrec"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// fecFlushServiceFn pads a partial FEC block on idle with empty real data frames so the
// tail gets repair frames. Receivers filter the empty payloads. Bounded by K.
func (rg *RouteGroup) fecFlushServiceFn(_ time.Duration) {
	if rg.mux == nil || !rg.mux.fecEnabled || rg.mux.fecStriper == nil {
		return
	}
	if rg.mux.activeLegCount() < 2 {
		return // no coding on one leg, so padding would never fill the block
	}
	lastSent := time.Unix(0, rg.lastSent.Load())
	if !fecShouldFlush(time.Now(), lastSent, fecDefaultIdleFlush, rg.mux.fecStriper.hasPartialBlock()) {
		return
	}
	for i := 0; i < rg.knInt(routersettings.FECK) && rg.mux.fecStriper.hasPartialBlock(); i++ {
		if err := rg.writePaddingFrame(); err != nil {
			return
		}
	}
}

func (rg *RouteGroup) startOffServiceLoops() {
	go rg.servicePacketLoop("keep-alive", rg.cfg.KeepAliveInterval, rg.keepAliveServiceFn, nil)
	// Detect legs that black-hole beyond the first hop, which tp.IsClosed cannot see, and drop
	// them so self-heal redials (issue #2).
	go rg.serviceKnobLoop("leg-liveness", routersettings.LegLivenessInterval, rg.legLivenessServiceFn)
	// Catch in seconds a leg that drops bulk data but still echoes liveness pings, by checking
	// per-leg recv progress against an open reorder gap.
	go rg.serviceKnobLoop("leg-dataprogress", routersettings.LegDataProgressInterval, rg.legDataProgressServiceFn)
	// Refresh send windows four times a second, since at the rebuild cadence they grew too
	// slowly and capped uploads. Gated while nothing is unacked, woken by writes.
	go rg.serviceKnobLoopGated("send-window", routersettings.SendWindowRefreshInterval, rg.windowServiceFn, rg.muxDormant)
	// Send a SACK when a gap passes reorderTimeout with no arrivals to trigger one. Gated,
	// since a gap opens only on a packet, which wakes it.
	go rg.serviceKnobLoopGated("reorder-stall", routersettings.ReorderStallInterval, rg.reorderStallServiceFn, rg.muxDormant)
	// Re-send the full standby/active set so a lost signal corrects itself (CapLegState).
	// Gated, as it is a no-op below two legs.
	go rg.serviceKnobLoopGated("legstate-resync", routersettings.LegStateResyncInterval, rg.legStateResyncServiceFn, rg.singleLegDormant)
	// CapUniDir flip controller, run on both ends so the direction mapping flips together.
	// Gated, since it needs two leg classes.
	go rg.serviceKnobLoopGated("unidir-flip", routersettings.UnidirFlipInterval, rg.unidirFlipServiceFn, rg.singleLegDormant)
	// The rotation loop is not started here, since SetRotation runs later and spawns it itself.
}

// rotationServiceFn runs on_tick on a leg snapshot, dropping legs before adding one. The
// add is synchronous, so a slow dial delays only this group's next tick.
func (rg *RouteGroup) rotationServiceFn(_ time.Duration) {
	rg.mu.Lock()
	hook := rg.rotationHook
	applyAdd := rg.rotationApplyAdd
	applyAddForward := rg.rotationApplyAddForward
	info := rg.legChangeInfo
	legs := rg.snapshotLegs()
	shown := rg.legIDsLocked() // what each index in legs means
	rg.mu.Unlock()
	// A tunnel the shape parked back in the pool holds one leg until it is
	// promoted again, so the policy has nothing to grow or shrink.
	if hook == nil || rg.standbyTunnel() {
		return
	}
	// Re-read the self-heal target each tick, since pool size is a runtime tunable and
	// self-heal must not redial beyond a lowered size.
	if st, ok := hook.(SelfHealTargeter); ok {
		if target, ok := st.SelfHealTarget(); ok {
			rg.setSelfHealTarget(target)
		}
	}
	action := hook.OnTick(info, legs)
	if len(action.DropLegs) == 0 && !action.AddLeg && !action.AddForwardLeg &&
		len(action.DemoteToStandby) == 0 && len(action.PromoteFromStandby) == 0 {
		return
	}

	// on_tick names legs by index into the snapshot it was shown. Legs may have
	// been pruned while it ran, so every index becomes a transport ID here.
	promote := legIDsAt(shown, action.PromoteFromStandby)
	demote := legIDsAt(shown, action.DemoteToStandby)
	drop := legIDsAt(shown, action.DropLegs)

	// Promote and demote first. They only flip the standby flag, so the leg stays alive but
	// unselected.
	var demotedTps []uuid.UUID
	if rg.mux != nil {
		for _, id := range promote {
			// Promote through the hysteresis so a park with a reason holds legParkMinHold. It also
			// mirrors to the peer and emits the event.
			rg.promoteLegAdaptive(id, "policy tick promoted the leg from standby")
		}
		for _, id := range demote {
			if _, _, ok := rg.setLegStandbyByID(id, true); !ok {
				continue
			}
			// Tell the peer to stop striping onto this leg, or bulk downloads stall.
			rg.sendLegStateByID(id, true)
			demotedTps = append(demotedTps, id)
		}
	}

	// Resend the demoted legs' unacked data on an active leg before it ages out of the retx
	// buffer and wedges the no-skip reorder. Run before DropLegs.
	if len(demotedTps) > 0 {
		// Only the demoted legs' sequences (plus unattributed ones) are stranded. Flushing the
		// whole window duplicated far more data than the payload.
		if seqs := rg.mux.heldRetxSeqsOnTps(demotedTps); len(seqs) > 0 {
			rg.mux.retxReqFlush.Add(uint64(len(seqs)))
			if err := rg.resendSeqs(seqs); err != nil {
				rg.logger.WithError(err).Debug("demote retx flush: no active leg to resend on")
			}
		}
	}

	if len(drop) > 0 {
		// A dropped active leg strands its in-flight data with no SACK coming. Note its transports
		// before the drop, then resend on a survivor or the reorder gap wedges.
		var droppedTps []uuid.UUID
		if rg.mux != nil {
			for _, id := range drop {
				if standby, ok := rg.legStandbyByID(id); ok && !standby {
					droppedTps = append(droppedTps, id)
				}
			}
		}
		rg.dropLegs(drop)
		rg.resendHeldOn(droppedTps, "drop")
	}

	if action.AddLeg && applyAdd != nil {
		applyAdd(action.ExcludeHops)
	}

	// Forward-only widen adds an upstream leg without touching the reverse set. Without that
	// callback, fall back to the full-duplex add.
	if action.AddForwardLeg {
		if applyAddForward != nil {
			applyAddForward(action.ExcludeHops)
		} else if applyAdd != nil {
			applyAdd(action.ExcludeHops)
		}
	}
}

// legLivenessServiceFn pings each leg end to end and drops legs missing
// legPongMissThreshold echoes, since a dead far transport leaves the local one open.
func (rg *RouteGroup) legLivenessServiceFn(_ time.Duration) {
	if rg.isClosed() {
		return
	}
	rg.topUpBelowTarget()

	type legProbe struct {
		tp   *transport.ManagedTransport
		rule routing.Rule
		id   uuid.UUID
	}
	rg.mu.Lock()
	probes := make([]legProbe, 0, len(rg.legs))
	for _, lg := range rg.legs {
		tp := lg.tp
		if tp == nil || tp.Closed() || lg.fwd == nil {
			continue
		}
		probes = append(probes, legProbe{tp: tp, rule: lg.fwd, id: tp.Entry.ID})
	}
	rg.mu.Unlock()

	// Probe single-leg groups too, since self-heal ignores target<=1 and a lone black hole
	// would never be replaced. Only an empty group is skipped.
	if len(probes) == 0 {
		return
	}

	live := make(map[uuid.UUID]struct{}, len(probes))
	for _, p := range probes {
		live[p.id] = struct{}{}
	}

	// Tally the previous cycle's echoes; a leg already probed that missed
	// legPongMissThreshold consecutive cycles is declared black-holing.
	var dead []uuid.UUID
	rg.legLivenessMu.Lock()
	for _, p := range probes {
		if rg.legPongSeen[p.id] {
			rg.legMissed[p.id] = 0
		} else if _, probed := rg.legMissed[p.id]; probed {
			rg.legMissed[p.id]++
			if rg.legMissed[p.id] >= rg.knInt(routersettings.LegPongMissThreshold) {
				dead = append(dead, p.id)
			}
		}
		rg.legPongSeen[p.id] = false
	}
	for id := range rg.legMissed {
		if _, ok := live[id]; !ok {
			delete(rg.legMissed, id)
			delete(rg.legPongSeen, id)
		}
	}
	staleBeforeMs := time.Now().UTC().UnixNano()/int64(time.Millisecond) -
		int64(rg.knInt(routersettings.LegPongMissThreshold)+2)*rg.knDur(routersettings.LegLivenessInterval).Milliseconds()
	for ts := range rg.inflightPings {
		if ts < staleBeforeMs {
			delete(rg.inflightPings, ts)
		}
	}
	rg.legLivenessMu.Unlock()

	if len(dead) > 0 {
		if len(probes) < 2 {
			// Never drop the sole leg. Dial a disjoint replacement and drop the dead one once it is live.
			rg.healSoleBlackHoledLeg(dead[0])
		} else {
			rg.pruneLivenessDeadLegs(dead)
		}
	}

	// Each send timestamp is offset per leg so same-ms probes do not collide in inflightPings.
	deadSet := make(map[uuid.UUID]struct{}, len(dead))
	for _, d := range dead {
		deadSet[d] = struct{}{}
	}
	baseMs := time.Now().UTC().UnixNano() / int64(time.Millisecond)
	for offset, p := range probes {
		if _, ok := deadSet[p.id]; ok {
			continue
		}
		ts := baseMs + int64(offset)
		rg.legLivenessMu.Lock()
		rg.inflightPings[ts] = p.id
		if _, ok := rg.legMissed[p.id]; !ok {
			rg.legMissed[p.id] = 0 // mark probed so the next cycle counts misses
		}
		rg.legLivenessMu.Unlock()
		throughput := rg.networkStats.RemoteThroughput()
		packet := routing.MakePingPacket(p.rule.NextRouteID(), ts, throughput)
		if err := rg.writePacket(context.Background(), p.tp, packet, p.rule.KeyRouteID()); err != nil {
			rg.logger.WithError(err).Debugf("leg-liveness: probe write failed on leg %s", p.id)
		}
	}
}

// reorderStallServiceFn asks for a retransmit (via SACK) of a stuck frontier. It never
// skips the gap, which would corrupt the ordered byte stream (bad record mac).
func (rg *RouteGroup) reorderStallServiceFn(_ time.Duration) {
	if rg.isClosed() || rg.mux == nil || rg.isRemoteClosed() {
		return
	}
	// A gap past reorderTimeout means the arrival-driven SACK is not firing, so send one now.
	// Never skip the gap, or the stream is corrupted.
	gapAge := rg.mux.gapAge()
	if gapAge > routersettings.ReorderTimeout.Duration() {
		// Log the wedge (seq, backlog, gap age, active legs), throttled to about once per
		// reorderTimeout.
		ticks := rg.reorderWedgeTicks.Add(1)
		if ticks == 1 || gapAge > rg.reorderWedgeLoggedAt+routersettings.ReorderTimeout.Duration() {
			active := rg.mux.activeLegCount()
			seq := rg.mux.reorderNextSeq()
			pending := rg.mux.reorderPending()
			rg.logger.Warnf("reorder-WEDGE: frontier stuck at seq=%d for %v, pending=%d packets dammed, active_legs=%d — sender retransmit not refilling the gap (SACK re-sent)",
				seq, gapAge.Truncate(time.Millisecond), pending, active)
			rg.reorderWedgeLoggedAt = gapAge
			if ticks == 1 {
				// Record the event on first detection, so `visor state --select diag` keeps it beyond the
				// log ring.
				rg.reorderWedgeStartNano.Store(time.Now().UnixNano())
				// Keep the seconds that led here, which are gone by the time
				// anyone reads this warning.
				flightrec.Snapshot("reorder-wedge")
				rg.reorderWedgeSeq.Store(seq)
				rg.noteMuxEvent(MuxEvent{
					Event:    MuxEventReorderWedge,
					By:       MuxByLocal,
					LegIndex: -1,
					Legs:     active,
					Reason: fmt.Sprintf("frontier stuck at seq=%d for %v, pending=%d, active_legs=%d",
						seq, gapAge.Truncate(time.Millisecond), pending, active),
				})
			}
		}
		if err := rg.sendSACK(); err != nil {
			rg.logger.WithError(err).Debug("reorder-stall SACK failed")
		}
	} else if ticks := rg.reorderWedgeTicks.Swap(0); ticks > 0 {
		// Gap cleared — log the recovery so the wedge's duration is bounded in the log.
		var held time.Duration
		if startNano := rg.reorderWedgeStartNano.Swap(0); startNano != 0 {
			held = time.Since(time.Unix(0, startNano))
		}
		seq := rg.reorderWedgeSeq.Load()
		rg.reorderWedges.Add(1)
		if ms := held.Milliseconds(); ms > rg.reorderWedgeLongestMs.Load() {
			rg.reorderWedgeLongestMs.Store(ms)
		}
		rg.logger.Infof("reorder-wedge CLEARED after %d stall ticks (frontier advancing again)", ticks)
		rg.noteMuxEvent(MuxEvent{
			Event:    MuxEventReorderWedgeCleared,
			By:       MuxByLocal,
			LegIndex: -1,
			Legs:     rg.mux.activeLegCount(),
			Reason:   fmt.Sprintf("seq=%d after %v, %d ticks", seq, held.Truncate(100*time.Millisecond), ticks),
		})
		rg.reorderWedgeLoggedAt = 0
	}
}

// legStateResyncServiceFn re-sends our whole aux standby set so a lost LegStatePacket
// cannot desync the ends. Leg 0 is never signaled. No-op without CapLegState.
func (rg *RouteGroup) legStateResyncServiceFn(_ time.Duration) {
	if rg.isClosed() || rg.mux == nil || !rg.mux.legStateEnabled || rg.isRemoteClosed() {
		return
	}
	rg.mu.Lock()
	ids := rg.legIDsLocked()
	rg.mu.Unlock()
	// Each leg's state is read again by transport ID just before it is sent, so
	// a leg removed mid-loop is skipped and no other leg is skipped with it.
	for _, id := range ids[min(1, len(ids)):] {
		standby, ok := rg.legStandbyByID(id)
		if !ok {
			continue
		}
		if standby && rg.legParkedByPeer(id) {
			// This park is the peer's. Echoing it back would hold the leg down from both ends. Its
			// promote clears the record (notePeerLegState).
			continue
		}
		rg.sendLegStateByID(id, standby)
	}
}

func (rg *RouteGroup) legDataProgressServiceFn(_ time.Duration) {
	if rg.isClosed() || rg.mux == nil {
		return
	}

	rg.mu.Lock()
	tpsCopy := legTransports(rg.legs)
	manual := !rg.standbyNewLegs
	// Read with the legs, so index i names the same leg in all three.
	stats := rg.mux.snapshotLegs()
	standbyAt := make([]bool, len(tpsCopy))
	for i := range tpsCopy {
		standbyAt[i] = rg.mux.isLegStandby(i)
	}
	rg.mu.Unlock()

	type legRecv struct {
		id      uuid.UUID
		recv    uint64
		standby bool
		direct  bool
		closed  bool
	}
	legs := make([]legRecv, 0, len(tpsCopy))
	for i, tp := range tpsCopy {
		if tp == nil || i >= len(stats) {
			continue
		}
		legs = append(legs, legRecv{
			id:      tp.Entry.ID,
			recv:    stats[i].PayloadBytes, // payload only: control frames (SACKs) must not elect a leader while the peer downloads
			standby: standbyAt[i],
			direct:  rg.mux.legIsDirectTp(tp),
			closed:  tp.Closed(),
		})
	}

	// Only judge when the receiver is genuinely stuck on a missing sequence.
	gapStuck := rg.mux.gapAge() >= rg.knDur(routersettings.LegDataStallGapAge)

	// Compute per-leg recv deltas vs the last sample and refresh the snapshot.
	rg.legLivenessMu.Lock()
	perDelta := make(map[uuid.UUID]uint64, len(legs))
	// A leg seen for the first time has no baseline yet: its zero delta says
	// nothing about delivery, so it is not judged until the next sample.
	baseline := make(map[uuid.UUID]bool, len(legs))
	var aggDelta uint64
	liveIDs := make(map[uuid.UUID]struct{}, len(legs))
	for _, l := range legs {
		liveIDs[l.id] = struct{}{}
		if prev, ok := rg.legRecvSnap[l.id]; ok && l.recv >= prev {
			baseline[l.id] = true
			d := l.recv - prev
			perDelta[l.id] = d
			aggDelta += d
		}
		rg.legRecvSnap[l.id] = l.recv
	}
	for id := range rg.legRecvSnap {
		if _, ok := liveIDs[id]; !ok {
			delete(rg.legRecvSnap, id)
		}
	}
	rg.legLivenessMu.Unlock()

	deltas := make([]legRecvDelta, 0, len(legs))
	for _, l := range legs {
		deltas = append(deltas, legRecvDelta{id: l.id, delta: perDelta[l.id], standby: l.standby || !baseline[l.id]})
	}

	// Under CapUniDir, log fan-out only while data moves, throttled, warning on lasting faults.
	if rg.mux.isDirectional() && aggDelta > 0 {
		received := make([]dirLegReceived, len(legs))
		var revActive, revStandby, directRecv int
		for i, l := range legs {
			received[i] = dirLegReceived{bytes: perDelta[l.id], direct: l.direct, standby: l.standby, closed: l.closed}
			if perDelta[l.id] == 0 {
				continue
			}
			switch {
			case l.direct:
				directRecv++
			case l.standby:
				revStandby++
			default:
				revActive++
			}
		}
		direction := "upload"
		var misplaced uint64
		if rg.initiator {
			direction = "download"
			misplaced = rg.mux.downloadMisplacedBytes(received)
		}
		if misplaced > aggDelta/dirMisplacedShareDivisor {
			rg.dirMisplacedTicks++
		} else {
			rg.dirMisplacedTicks = 0
		}
		rg.dirFanoutTicks++
		if rg.dirMisplacedTicks == dirMisplacedTicksWarn || (rg.dirMisplacedTicks > 0 && rg.dirMisplacedTicks%10 == 0) {
			rg.logger.Warnf("unidir fan-out: download on reverse_active=%d reverse_STANDBY=%d direct=%d legs, %dB of %dB on legs this end did not select for it — the exit is not honoring the mirrored active set (reorder-frontier over-subscription)",
				revActive, revStandby, directRecv, misplaced, aggDelta)
		} else if rg.dirFanoutTicks == 1 || rg.dirFanoutTicks%10 == 0 {
			rg.logger.Debugf("unidir fan-out: %s on reverse_active=%d reverse_STANDBY=%d direct=%d legs (moved %dB)",
				direction, revActive, revStandby, directRecv, aggDelta)
		}
	} else {
		rg.dirFanoutTicks = 0
		rg.dirMisplacedTicks = 0
	}
	dead := selectDataStalledLegsWith(rg.knobs(), deltas, gapStuck)
	if len(dead) > 0 {
		// Park, don't remove, in manual mode or with a stuck frontier, or in-flight data is orphaned
		// and the reorder wedges. Remove only a black hole with a healthy frontier.
		switch stalledLegAction(manual, gapStuck) {
		case legStallIgnore:
			// With no gap, the peer just chose not to send on these legs. That is idle, not stalled,
			// so do not park them.
			rg.logger.Debugf("leg-dataprogress: %d leg(s) idle but frontier healthy (gap age %v) — idle is not stalled, not parking",
				len(dead), rg.mux.gapAge())
		case legStallPark:
			reason := "frontier stuck — parking avoids orphaning in-flight (retransmits keep landing)"
			if manual {
				reason = "manual mode — pinned set kept for recovery"
			}
			rg.logger.Infof("leg-dataprogress: parking %d stalled leg(s) to warm standby (%s; reorder gap age %v, stuck=%v)",
				len(dead), reason, rg.mux.gapAge(), gapStuck)
			rg.demoteStalledLegs(dead)
		default:
			rg.logger.Infof("leg-dataprogress: fast-pruning %d data-black-holing leg(s) (delivered a negligible share of the fastest leg over %v while group moved %dB; reorder gap age %v, stuck=%v)",
				len(dead), rg.knDur(routersettings.LegDataProgressInterval), aggDelta, rg.mux.gapAge(), gapStuck)
			rg.pruneLivenessDeadLegs(dead)
		}
	}

	// A sole leg that sends but never delivers payload escapes both prunes, so dial a
	// replacement, bypassing the target<=1 gate.
	activeCnt, soleSent, soleRecv := 0, uint64(0), uint64(0)
	for i, tp := range tpsCopy {
		if tp == nil || i >= len(stats) || standbyAt[i] {
			continue
		}
		activeCnt++
		soleSent, soleRecv = stats[i].SentBytes, stats[i].PayloadBytes
	}
	// Under CapUniDir the sole send leg may receive nothing by design. If the group receives
	// (aggDelta), do not reap it and lose the direct leg.
	if soleLegBlackHoleExempt(rg.mux.isDirectional(), aggDelta) {
		rg.soleBHTicks = 0
	} else if soleLegBlackHoled(activeCnt, soleSent, soleRecv) {
		rg.soleBHTicks++
		if rg.soleBHTicks >= rg.knInt(routersettings.LegSoleBlackHoleTicks) {
			rg.logger.Warnf("sole-leg black-hole: only active route sent %dB but delivered %dB of payload over %v — dialing a replacement route",
				soleSent, soleRecv, time.Duration(rg.knInt(routersettings.LegSoleBlackHoleTicks))*rg.knDur(routersettings.LegDataProgressInterval))
			rg.soleBHTicks = 0
			go rg.healReplaceSoleLeg()
		}
	} else {
		rg.soleBHTicks = 0
	}

	// Group shared bottlenecks (RFC 8382) before rebuilding weights, so each counts as one pipe
	// and redundant legs are parked.
	rg.enforceBottleneckGroups(perDelta)

	// Rebuild weights on this fast cadence so WeightModeCapacity tracks recent goodput within
	// seconds, not the ~5min keep-alive cadence.
	rg.mu.Lock()
	if rg.mux != nil && len(rg.legs) > 1 {
		rg.mux.rebuildWeights(rg.legs)
	}
	rg.mu.Unlock()

	// Park legs whose latency is too far off, such as a 2ms LAN leg beside 300ms ones, before
	// they open a reorder gap.
	rg.enforceLatencyBand(perDelta)
}

// serviceKnobLoop runs f each interval until the group closes, re-reading the knob every
// tick so it can be changed on a running visor.
func (rg *RouteGroup) serviceKnobLoop(name string, k *routersettings.Knob, f sendServicePacketFn) {
	rg.serviceKnobLoopGated(name, k, f, nil)
}

// serviceKnobLoopGated is serviceKnobLoop that stops its ticker and waits for a wake while
// dormant returns true (nil always ticks). See service_gate.go.
func (rg *RouteGroup) serviceKnobLoopGated(name string, k *routersettings.Knob, f sendServicePacketFn, dormant func() bool) {
	interval := rg.knDur(k)
	if interval <= 0 {
		select {
		case <-rg.remoteClosed:
		case <-rg.closed:
		}
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// parked is this loop's ticker state. The group counter lets signal() skip the mutex when
	// nothing is parked, so unwind it on every exit.
	parked := false
	defer func() {
		if parked {
			rg.wake.parked.Add(-1)
		}
	}()

	for {
		var wakeCh <-chan struct{}
		switch {
		case dormant == nil:
			// Ungated: tick unconditionally, exactly as before.
		case parked:
			// Take the wake channel before re-reading the gate, so a racing signal closes one we hold.
			wakeCh = rg.wake.wait()
			if !dormant() {
				rg.wake.parked.Add(-1)
				parked = false
				wakeCh = nil
				ticker.Reset(interval)
			}
		case dormant():
			// Register as parked before taking the channel and re-reading the gate, so a signal that
			// saw zero has already published its state.
			rg.wake.parked.Add(1)
			wakeCh = rg.wake.wait()
			if dormant() {
				// A stopped ticker's channel never fires again, so the select
				// below waits on the wake and the close channels alone.
				ticker.Stop()
				parked = true
			} else {
				rg.wake.parked.Add(-1)
				wakeCh = nil
			}
		}

		select {
		case <-rg.remoteClosed:
			rg.logger.Debugf("Remote got closed, stopping %s loop", name)
			return
		case <-rg.closed:
			rg.logger.Debugf("RouteGroup closed, stopping %s loop", name)
			return
		case <-ticker.C:
			// A tick buffered before Stop can still arrive once; f self-gates,
			// so running it while dormant is a no-op either way.
			f(interval)
		case <-wakeCh:
			// Woken from dormancy; the gate is re-evaluated at the top.
		}
		// The result says only whether this call saw the change first. The other
		// loops of the group have to move too.
		rg.refreshKnobs()
		if next := rg.knDur(k); next > 0 && next != interval {
			interval = next
			if !parked {
				ticker.Reset(interval)
			}
			rg.logger.Debugf("%s loop cadence moved to %s (%s)", name, interval, k.Name())
		}
	}
}

func (rg *RouteGroup) servicePacketLoop(name string, interval time.Duration, f sendServicePacketFn, trigger <-chan struct{}) {
	if interval <= 0 {
		// No keep-alive — routes persist indefinitely. Just wait for close.
		select {
		case <-rg.remoteClosed:
		case <-rg.closed:
		}
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-rg.remoteClosed:
			rg.logger.Debugf("Remote got closed, stopping %s loop", name)
			return
		case <-rg.closed:
			rg.logger.Debugf("RouteGroup closed, stopping %s loop", name)
			return
		case <-ticker.C:
			f(interval)
		case <-trigger:
			f(interval)
		}
	}
}

func (rg *RouteGroup) keepAliveServiceFn(interval time.Duration) {
	lastSent := time.Unix(0, rg.lastSent.Load())

	if time.Since(lastSent) < interval {
		return
	}

	if err := rg.sendKeepAlive(); err != nil {
		failures := rg.consecutiveWriteFailures.Add(1)
		if failures >= maxConsecutiveWriteFailures {
			rg.logger.Warnf("Closing RouteGroup after %d consecutive write failures: %v", failures, err)
			rg.setCloseReason(fmt.Sprintf("%d consecutive keepalive write failures: %v", failures, err))
			go func() { rg.Close() }() //nolint:errcheck,gosec
			return
		}
		rg.logger.Warnf("Failed to send keepalive: %v", err)
	} else {
		rg.consecutiveWriteFailures.Store(0)
	}

	// Prune dead transports and rebuild weights
	var droppedLegs []int
	if rg.mux != nil {
		rg.mu.Lock()
		droppedLegs = rg.pruneDeadTransports()
		if len(rg.legs) > 1 {
			rg.mux.rebuildWeights(rg.legs)
		}
		rg.mu.Unlock()
	}
	// Fire the policy hook unlocked, since it may call back into rg and take rg.mu.
	for _, idx := range droppedLegs {
		rg.fireLegChange("dropped", idx)
	}
	if len(droppedLegs) > 0 {
		rg.signalRotate()
		rg.maybeSelfHeal()
	}
}

// unidirFlipServiceFn flips the direction mapping when traffic asymmetry inverts, on both
// ends. No-op without CapUniDir.
func (rg *RouteGroup) unidirFlipServiceFn(_ time.Duration) {
	if rg.mux == nil {
		return
	}
	if flipped, changed := rg.mux.unidirFlipTick(); changed {
		if flipped {
			rg.logger.Info("unidir-flip: FLIPPED — upload is now the heavy direction, moved onto the mux (download on the direct leg)")
		} else {
			rg.logger.Info("unidir-flip: reverted — download is the heavy direction again, back on the mux (upload on the direct leg)")
		}
	}
}

// sackServiceFn is the periodic SACK sender, run as a service loop.
func (rg *RouteGroup) sackServiceFn(_ time.Duration) {
	if rg.mux == nil || !rg.mux.sackEnabled {
		return
	}
	if err := rg.sendSACK(); err != nil {
		rg.logger.WithError(err).Warn("Failed to send periodic SACK")
	}
}

// tlpServiceFn resends the in-flight tail on the fastest leg when a tail-loss probe is due,
// to fill a lost tail or draw a SACK. No-op otherwise.
func (rg *RouteGroup) tlpServiceFn(_ time.Duration) {
	if rg.mux == nil || !rg.mux.sackEnabled {
		return
	}
	seq, due := rg.mux.tlpProbeSeq(time.Now())
	if !due {
		return
	}
	rg.mux.tlpProbes.Add(1)
	rg.logger.Debugf("TLP: probing tail seq=%d after idle PTO", seq)
	if err := rg.resendSeqs([]uint32{seq}); err != nil {
		rg.logger.WithError(err).Debug("TLP: tail probe send failed")
	}
}

// windowServiceFn refreshes the per-leg send windows from the latest
// SACK-proven delivery and wakes a parked writer (see routeMux.waitSendWindow).
func (rg *RouteGroup) windowServiceFn(_ time.Duration) {
	if rg.isClosed() || rg.mux == nil {
		return
	}
	rg.mu.Lock()
	legs := append([]groupLeg(nil), rg.legs...)
	rg.mu.Unlock()
	rg.mux.refreshLegWindows(legs)
	rg.mux.signalWindow()
}
