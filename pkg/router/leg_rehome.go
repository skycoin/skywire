// Package router pkg/router/leg_rehome.go c2-net-routing
//
// Leg re-home (CapLegRehome) moves a standby group's chain into an active group by rewriting
// each edge's ConsumeRule, with no setup dial. See docs/design/leg-rehome.md.
package router

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// ErrRehomeUnsupported means the chain cannot move in place (no CapLegRehome or no mux). The
// caller falls back to poolSourcedLegFallback.
var ErrRehomeUnsupported = errors.New("leg re-home unsupported (peer did not negotiate CapLegRehome)")

// ErrRehomeNoAck means the exit refused or did not answer. Both groups are intact, so the
// caller may dial the leg instead.
var ErrRehomeNoAck = errors.New("re-home not acknowledged")

// legRehomeAckTimeout bounds the wait for the exit's ack. On timeout both groups are left
// unchanged.
func legRehomeAckTimeout() time.Duration { return routersettings.LegRehomeAckTimeout.Duration() }

// legRehomeHost is what a group needs from the router for an inbound re-home, since only the
// router holds the descriptor map.
type legRehomeHost interface {
	rehomeGroupFor(desc routing.RouteDescriptor) *RouteGroup
}

// rehomeGroupFor resolves a descriptor to its route group, live or still
// initializing. Implements legRehomeHost.
func (r *router) rehomeGroupFor(desc routing.RouteDescriptor) *RouteGroup {
	r.mx.Lock()
	defer r.mx.Unlock()
	if nrg, ok := r.rgsNs[desc]; ok && nrg != nil {
		return nrg.rg
	}
	if rg, ok := r.rgsRaw[desc]; ok {
		return rg
	}
	return nil
}

// rehomeWaiters holds in-flight requests by random 64-bit nonce, so a package-wide map
// cannot collide between routers.
var rehomeWaiters sync.Map // uint64 -> chan byte

// rehomeLeg is a detached chain: its two edge rules, first-hop transport and forward path.
type rehomeLeg struct {
	fwd  routing.Rule
	rvs  routing.Rule
	tp   *transport.ManagedTransport
	hops []routing.Hop
}

// RehomeStandbyLeg moves the standby group's chain into target as a mux leg. On any refusal
// or timeout both are left untouched. See docs/design/leg-rehome.md.
func (r *router) RehomeStandbyLeg(target, standby routing.RouteDescriptor) error {
	if target == standby {
		return errors.New("a group cannot re-home its own chain")
	}
	nrgTarget, err := r.lookupRouteGroup(target)
	if err != nil {
		return fmt.Errorf("target group: %w", err)
	}
	nrgStandby, err := r.lookupRouteGroup(standby)
	if err != nil {
		return fmt.Errorf("standby group: %w", err)
	}
	return rehomeChain(nrgTarget.rg, nrgStandby.rg)
}

// rehomeChain is the initiator sequence on two live groups, separate so the testbed can
// drive it without a router.
func rehomeChain(g, s *RouteGroup) error {
	if g.farEndPK() != s.farEndPK() {
		return fmt.Errorf("the two groups do not share a peer (%s vs %s)", g.farEndPK(), s.farEndPK())
	}
	if g.mux == nil || s.mux == nil || !g.mux.legRehomeEnabled || !s.mux.legRehomeEnabled {
		return g.poolSourcedLegFallback(s)
	}

	// A standby tunnel is one chain. A multi-leg group is refused rather than half moved.
	s.mu.Lock()
	legs := len(s.legs)
	var fwd routing.Rule
	var tp *transport.ManagedTransport
	if legs > 0 {
		fwd, tp = s.legs[0].fwd, s.legs[0].tp
	}
	s.mu.Unlock()
	if legs != 1 || fwd == nil || tp == nil {
		return fmt.Errorf("the standby group has %d legs; re-home moves a single-chain standby tunnel", legs)
	}
	if err := g.rehomeTransportFree(tp); err != nil {
		return err
	}

	nonce, err := newRehomeNonce()
	if err != nil {
		return err
	}
	wait := legAckExpect(nonce)

	// The request goes in-band in a DataPacket, since relays drop a LegRehomePacket type they do
	// not know. The raw packet is now only answered.
	chain := &rehomeLeg{fwd: fwd, tp: tp}
	if err := s.writeLegControl(chain, nonce, g.desc.SrcPort(), g.desc.DstPort(), 0, legControlInBand); err != nil {
		wait.cancel()
		return fmt.Errorf("send re-home request: %w", err)
	}
	globalMuxCounters.legRehomesSent.Add(1)

	flags, answered := wait.await(func() {
		if err := rehomeFinish(g, s, tp, nonce); err != nil {
			s.logger.WithError(err).Debug("Re-home: a late ack could not be followed")
		}
	})
	if !answered {
		globalMuxCounters.legRehomesFailed.Add(1)
		// Log the far end and first hop, to tell a refusing exit from a hop that never relayed.
		far := s.farEndPK()
		s.logger.WithField("tp_id", tp.Entry.ID).
			WithField("far_end", far.String()).
			WithField("first_hop", tp.Remote().String()).
			WithField("direct", tp.Remote() == far).
			WithField("route_id", fwd.NextRouteID()).
			Debugf("Re-home: no ack within %s; compare leg_controls_inband_received at the far end", legRehomeAckTimeout())
		return fmt.Errorf("%w: no ack from %s (first hop %s) within %s; both groups left intact",
			ErrRehomeNoAck, far, tp.Remote(), legRehomeAckTimeout())
	}
	if !legAckPositive(flags) {
		globalMuxCounters.legRehomesFailed.Add(1)
		return fmt.Errorf("%w: peer %s refused; both groups left intact", ErrRehomeNoAck, s.farEndPK())
	}
	return rehomeFinish(g, s, tp, nonce)
}

// rehomeFinish moves the initiator's end of the chain on tp from s to g, once
// the peer has acked the move of its own end.
func rehomeFinish(g, s *RouteGroup, tp *transport.ManagedTransport, nonce uint64) error {
	globalMuxCounters.legRehomesAcked.Add(1)

	reason := fmt.Sprintf("rehome from :%d", s.desc.DstPort())
	leg, err := s.detachLegForRehome(tp.Entry.ID, reason)
	if err != nil {
		return err
	}
	idx, err := g.adoptRehomedLeg(leg, reason, false)
	if err != nil {
		return err
	}

	// Commit goes through the target group's rules and mux, which own the chain at the exit now.
	if err := g.writeLegControl(leg, nonce, g.desc.SrcPort(), g.desc.DstPort(),
		routing.LegRehomeCommit, legControlInBand); err != nil {
		g.logger.WithError(err).Warnf("Re-home: failed to send the commit for leg %d", idx)
	}
	s.noteTunnelConsumed(g.desc.DstPort())
	go func() {
		if err := s.Close(); err != nil {
			s.logger.WithError(err).Debug("Re-home: closing the consumed standby group")
		}
	}()
	// Name the moved chain's transport and whether it is direct, for per-attempt audit.
	peer := g.farEndPK()
	g.logger.WithField("first_hop", tp.Remote().String()).
		WithField("direct", tp.Remote() == peer).
		WithField("tp", tp.Entry.ID.String()).
		Infof("Re-homed the chain of standby group :%d into :%d as leg %d",
			s.desc.DstPort(), g.desc.DstPort(), idx)
	return nil
}

// poolSourcedLegFallback will dial a leg on the pool's plan when a chain cannot move in
// place. Until built it only reports re-home as unavailable.
func (rg *RouteGroup) poolSourcedLegFallback(standby *RouteGroup) error {
	rg.logger.Debugf("Re-home unavailable for the chain of :%d; it has to be spent by dialing a pool-sourced leg",
		standby.desc.DstPort())
	return ErrRehomeUnsupported
}

// handleLegRehomePacket handles every re-home phase. It never errors, since a bad packet
// just leaves both groups untouched.
func (rg *RouteGroup) handleLegRehomePacket(packet routing.Packet) error {
	nonce, srcPort, dstPort, flags, ok := packet.LegRehomeFields()
	if !ok {
		return nil
	}
	// A raw packet can only come from a peer that has not moved to the in-band
	// frame, so its answers go back in the dialect it can read.
	rg.dispatchLegControl(packet.RouteID(), nonce, srcPort, dstPort, flags, legControlLegacy)
	return nil
}

// dispatchLegControl is the phase switch for both the in-band and raw dialects. dialect says
// how to send the answer.
func (rg *RouteGroup) dispatchLegControl(routeID routing.RouteID, nonce uint64,
	srcPort, dstPort routing.Port, flags byte, dialect legControlDialect) {
	switch {
	case flags&(routing.LegRehomeAck|routing.LegRehomeRefused) != 0:
		if ch, loaded := rehomeWaiters.Load(nonce); loaded {
			select {
			case ch.(chan byte) <- flags:
			default:
			}
		}
	case flags&routing.LegRehomeCommit != 0:
		rg.commitRehomedLeg(routeID)
	case flags&routing.LegRehomeAdopt != 0:
		rg.acceptAdopt(routeID, nonce, srcPort, dstPort, dialect)
	case flags&routing.LegRehomeSplit != 0:
		rg.acceptSplit(routeID, nonce, srcPort, dstPort, dialect)
	default:
		rg.acceptRehome(routeID, nonce, srcPort, dstPort, dialect)
	}
}

// farEndPK returns the peer's key. Compare with the local key, since each edge's descriptor
// points at itself (Dst is local). Without noise config it uses Src.
func (rg *RouteGroup) farEndPK() cipher.PubKey {
	if local := rg.localPK; !local.Null() {
		if rg.desc.SrcPK() != local {
			return rg.desc.SrcPK()
		}
		if rg.desc.DstPK() != local {
			return rg.desc.DstPK()
		}
	}
	return rg.desc.SrcPK()
}

// acceptRehome is the exit half: the request arrived on THIS group's chain and
// names another group of the same peer as the chain's new owner.
func (rg *RouteGroup) acceptRehome(routeID routing.RouteID, nonce uint64, srcPort, dstPort routing.Port,
	dialect legControlDialect) {
	globalMuxCounters.legRehomesReceived.Add(1)
	id, via := rg.legChainByConsumeRule(routeID)
	target, err := rg.rehomeTarget(srcPort, dstPort)
	if err == nil && via == nil {
		err = fmt.Errorf("no leg holds consume rule %d", routeID)
	}
	if err == nil {
		err = target.rehomeTransportFree(via.tp)
	}
	var leg *rehomeLeg
	reason := fmt.Sprintf("rehome from :%d", rg.desc.DstPort())
	if err == nil {
		leg, err = rg.detachLegForRehome(id, reason)
	}
	if err == nil {
		// Adopt in standby, so we do not stripe onto the chain before the initiator rewrites its
		// rule. The commit promotes it.
		_, err = target.adoptRehomedLeg(leg, reason, true)
	}
	if err != nil {
		globalMuxCounters.legRehomesFailed.Add(1)
		rg.logger.WithError(err).Debug("Re-home refused")
		if via != nil {
			rg.replyRehomeOn(via, nonce, srcPort, dstPort, routing.LegRehomeRefused, dialect)
		}
		return
	}
	// This group seals the ack, not the target, since the initiator has not moved the chain yet
	// and opens it with this group's key.
	rg.replyRehomeOn(leg, nonce, srcPort, dstPort, routing.LegRehomeAck, dialect)
	rg.noteTunnelConsumed(dstPort)
	go func() {
		if err := rg.Close(); err != nil {
			rg.logger.WithError(err).Debug("Re-home: closing the consumed standby group")
		}
	}()
}

// commitRehomedLeg promotes a leg adopted in standby, once the initiator has rewritten its
// consume rule.
func (rg *RouteGroup) commitRehomedLeg(routeID routing.RouteID) {
	if rg.mux == nil {
		return
	}
	rg.mu.Lock()
	idx := rg.legByConsumeRuleLocked(routeID)
	if idx < 0 {
		rg.mu.Unlock()
		return
	}
	rg.mux.setLegStandby(idx, false)
	rg.mux.markLegReady(idx)
	tp, legs := rg.legs[idx].tp, len(rg.legs)
	hops := append([]routing.Hop(nil), rg.legHopsLocked(tpEntryID(tp))...)
	rg.mu.Unlock()
	rg.mux.signalWindow()
	rg.noteLegEvent(MuxEventLegPromoted, "rehome commit: the adopted chain now carries this group",
		MuxByPeer, idx, legs, tp, hops)
	rg.signalServiceWake()
}

// rehomeTarget mirrors the sender's ports onto this chain's PK pair, so a re-home stays
// between the same two visors.
func (rg *RouteGroup) rehomeTarget(srcPort, dstPort routing.Port) (*RouteGroup, error) {
	if rg.mux == nil || !rg.mux.legRehomeEnabled {
		return nil, ErrRehomeUnsupported
	}
	if rg.rehomeHost == nil {
		return nil, errors.New("this route group is not registered with a router")
	}
	desc := routing.NewRouteDescriptor(rg.desc.SrcPK(), rg.desc.DstPK(), dstPort, srcPort)
	target := rg.rehomeHost.rehomeGroupFor(desc)
	if target == nil {
		return nil, fmt.Errorf("no route group for %s", desc.String())
	}
	if target == rg {
		return nil, errors.New("a group cannot re-home its own chain")
	}
	if target.mux == nil || !target.mux.legRehomeEnabled {
		return nil, ErrRehomeUnsupported
	}
	if target.desc.DstPK() != rg.desc.DstPK() {
		return nil, errors.New("the target group belongs to a different peer")
	}
	return target, nil
}

// replyRehomeOn answers over a leg. The next-hop route ID is unchanged by the rewrite.
func (rg *RouteGroup) replyRehomeOn(leg *rehomeLeg, nonce uint64, srcPort, dstPort routing.Port, flags byte,
	dialect legControlDialect) {
	if err := rg.writeLegControl(leg, nonce, srcPort, dstPort, flags, dialect); err != nil {
		rg.logger.WithError(err).Debug("Re-home: failed to answer the request")
	}
}

// rehomeTransportFree enforces the mux invariant a dialed aux leg is held to
// (appendRouteToGroup): no two legs of one group may share a transport.
func (rg *RouteGroup) rehomeTransportFree(tp *transport.ManagedTransport) error {
	if tp == nil {
		return errors.New("the chain has no transport")
	}
	rg.mu.Lock()
	defer rg.mu.Unlock()
	for _, lg := range rg.legs {
		held := lg.tp
		if held != nil && held.Entry.ID == tp.Entry.ID {
			return fmt.Errorf("refusing to re-home: transport %s is already a leg of this group", tp.Entry.ID)
		}
	}
	return nil
}

// legChainByConsumeRule names the leg routeID arrives on: its transport ID and
// the chain a reply rides. The ID is uuid.Nil and the chain nil when no leg does.
func (rg *RouteGroup) legChainByConsumeRule(routeID routing.RouteID) (uuid.UUID, *rehomeLeg) {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	idx := rg.legByConsumeRuleLocked(routeID)
	if idx < 0 || rg.legs[idx].tp == nil || rg.legs[idx].fwd == nil {
		return uuid.Nil, nil
	}
	return rg.legs[idx].tp.Entry.ID, &rehomeLeg{fwd: rg.legs[idx].fwd, tp: rg.legs[idx].tp}
}

// detachLegForRehome removes the leg without deleting its rules, which are about to be
// rewritten for another group.
func (rg *RouteGroup) detachLegForRehome(id uuid.UUID, reason string) (*rehomeLeg, error) {
	rg.mu.Lock()
	idx := rg.legIndexLocked(id)
	if idx < 0 || rg.legs[idx].rvs == nil {
		rg.mu.Unlock()
		return nil, fmt.Errorf("no leg on transport %s to re-home", id)
	}
	leg := &rehomeLeg{fwd: rg.legs[idx].fwd, rvs: rg.legs[idx].rvs, tp: rg.legs[idx].tp}
	leg.hops = rg.legHopsLocked(tpEntryID(leg.tp))
	rg.legs = append(rg.legs[:idx], rg.legs[idx+1:]...)
	if rg.mux != nil {
		rg.compactMuxLocked(idx)
		rg.mux.rebuildWeights(rg.legs)
	}
	rg.forgetLeg(tpEntryID(leg.tp))
	rg.noteLegEvent(MuxEventLegRemoved, reason+": the chain left this group", MuxByLocal,
		idx, len(rg.legs), leg.tp, leg.hops)
	rg.mu.Unlock()
	rg.fireLegChange("rehomed-away", idx)
	return leg, nil
}

// adoptRehomedLeg re-points both edge rules to this group's descriptor, saves them under the
// same route IDs and appends the leg.
func (rg *RouteGroup) adoptRehomedLeg(leg *rehomeLeg, reason string, standby bool) (int, error) {
	if leg == nil {
		return -1, errors.New("no leg to adopt")
	}
	fwd, err := rehomeForwardRule(leg.fwd, rg.desc)
	if err != nil {
		return -1, err
	}
	rvs, err := rehomeConsumeRule(leg.rvs, rg.desc)
	if err != nil {
		return -1, err
	}
	if err := rg.rt.SaveRule(rvs); err != nil {
		return -1, fmt.Errorf("save the re-homed consume rule: %w", err)
	}
	if err := rg.rt.SaveRule(fwd); err != nil {
		return -1, fmt.Errorf("save the re-homed forward rule: %w", err)
	}

	rg.mu.Lock()
	idx := rg.appendLegLocked(fwd, rvs, leg.tp)
	rg.resetLegLiveness(tpEntryID(leg.tp))
	if rg.mux != nil {
		rg.syncMuxLegsLocked()
		rg.mux.rebuildWeights(rg.legs)
		// The chain is already established, so it needs no aux-leg handshake to
		// become selectable. Set under rg.mu, while idx still names this leg.
		rg.mux.markLegReady(idx)
		rg.mux.setLegStandby(idx, standby)
	}
	rg.noteLegEvent(MuxEventLegAdded, reason, MuxByOperator, idx, len(rg.legs), leg.tp, leg.hops)
	rg.mu.Unlock()

	if len(leg.hops) > 0 {
		rg.recordLegRoute(leg.hops, nil)
	}
	if !standby {
		rg.noteLegEvent(MuxEventLegPromoted, reason, MuxByOperator, idx, rg.legCount(),
			leg.tp, leg.hops)
	}
	rg.signalServiceWake()
	rg.fireLegChange("rehomed-in", idx)
	return idx, nil
}

// noteTunnelConsumed records that the chain moved to port into, so the app does not treat it
// as a death and start a redial storm.
func (rg *RouteGroup) noteTunnelConsumed(into routing.Port) {
	rg.noteMuxEvent(MuxEvent{
		Event: MuxEventTunnelConsumed, By: MuxByOperator, LegIndex: -1, Legs: 0,
		Reason: fmt.Sprintf("tunnel consumed: its chain is now a mux leg of :%d", into),
	})
}

// rehomeConsumeRule returns the consume rule with desc and the same key route ID, which must
// not change.
func rehomeConsumeRule(old routing.Rule, desc routing.RouteDescriptor) (routing.Rule, error) {
	if old == nil || old.Type() != routing.RuleReverse {
		return nil, errors.New("re-home expects a consume (reverse) rule")
	}
	return routing.ConsumeRule(old.KeepAlive(), old.KeyRouteID(),
		desc.SrcPK(), desc.DstPK(), desc.SrcPort(), desc.DstPort()), nil
}

// rehomeForwardRule returns the forward rule with desc, keeping next-hop ID and transport,
// so the rules table shows the new owner.
func rehomeForwardRule(old routing.Rule, desc routing.RouteDescriptor) (routing.Rule, error) {
	if old == nil || old.Type() != routing.RuleForward {
		return nil, errors.New("re-home expects a forward rule")
	}
	return routing.ForwardRule(old.KeepAlive(), old.KeyRouteID(), old.NextRouteID(), old.NextTransportID(),
		desc.SrcPK(), desc.DstPK(), desc.SrcPort(), desc.DstPort()), nil
}

// newRehomeNonce mints the 64-bit value that ties a request, its ack and its
// commit together.
func newRehomeNonce() (uint64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, fmt.Errorf("re-home nonce: %w", err)
	}
	return binary.BigEndian.Uint64(b[:]), nil
}
