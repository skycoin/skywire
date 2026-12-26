// Package router pkg/router/leg_split.go c2-net-routing
//
// Leg split, the reverse of re-home, turns a mux leg back into a standby group without
// dialing (routing.LegRehomeSplit, CapLegRehome), so the pool keeps the chain.
package router

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// ErrSplitUnsupported means no CapLegRehome, no mux or no registering router. The caller
// then retires the leg (closeReleasedLeg).
var ErrSplitUnsupported = fmt.Errorf("%w: leg split unavailable", ErrRehomeUnsupported)

// splitPortFirst is the bottom of the local port range for split-out groups, above app ports.
// Collisions are retried in splitGroupPort.
const splitPortFirst = 16384

// legSplitHost is what a split needs beyond legRehomeHost, a free local port and
// registration. Without it a group cannot split.
type legSplitHost interface {
	// splitGroupPort reserves a local port no live group of this router is
	// using with the same peer.
	splitGroupPort(base routing.RouteDescriptor) (routing.Port, error)
	// registerSplitGroup publishes a group built outside the dial and accept
	// paths, so packets arriving on its chain reach it.
	registerSplitGroup(rg *RouteGroup) error
}

// splitGroupPort implements legSplitHost: a random port in the ephemeral range
// that no route group of this router already holds against the same peer.
func (r *router) splitGroupPort(base routing.RouteDescriptor) (routing.Port, error) {
	for range 32 {
		port, err := randomSplitPort()
		if err != nil {
			return 0, err
		}
		desc := routing.NewRouteDescriptor(base.SrcPK(), base.DstPK(), port, base.DstPort())
		r.mx.Lock()
		_, ns := r.rgsNs[desc]
		_, raw := r.rgsRaw[desc]
		r.mx.Unlock()
		if !ns && !raw {
			return port, nil
		}
	}
	return 0, errors.New("no free local port for the split-out standby group")
}

// registerSplitGroup publishes the group unwrapped, since it carries no app stream and is
// not a dialable tunnel.
func (r *router) registerSplitGroup(rg *RouteGroup) error {
	if rg == nil {
		return errors.New("no group to register")
	}
	r.mx.Lock()
	defer r.mx.Unlock()
	if _, ok := r.rgsNs[rg.desc]; ok {
		return fmt.Errorf("a route group already holds %s", rg.desc.String())
	}
	if _, ok := r.rgsRaw[rg.desc]; ok {
		return fmt.Errorf("a route group is initializing on %s", rg.desc.String())
	}
	r.rgsNs[rg.desc] = &NoiseRouteGroup{rg: rg, Conn: rg}
	return nil
}

// randomSplitPort picks one port in [splitPortFirst, 65535].
func randomSplitPort() (routing.Port, error) {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, fmt.Errorf("split port: %w", err)
	}
	return routing.Port(splitPortFirst + binary.BigEndian.Uint16(b[:])%(65535-splitPortFirst)), nil
}

// splitLeg is the initiator sequence turning the leg on id into a standby group. On any
// refusal the leg stays and the caller retires it.
func (rg *RouteGroup) splitLeg(id uuid.UUID, reason string) (*RouteGroup, error) {
	if rg.mux == nil || !rg.mux.legRehomeEnabled {
		return nil, ErrSplitUnsupported
	}
	host, ok := rg.rehomeHost.(legSplitHost)
	if !ok || host == nil {
		return nil, fmt.Errorf("%w: this route group has no host to register the standby group with", ErrSplitUnsupported)
	}

	rg.mu.Lock()
	legs := len(rg.legs)
	var fwd routing.Rule
	var tp *transport.ManagedTransport
	if idx := rg.legIndexLocked(id); idx >= 0 {
		fwd, tp = rg.legs[idx].fwd, rg.legs[idx].tp
	}
	rg.mu.Unlock()
	// A group's LAST leg is the group: splitting it off would leave the app's
	// session with no route at all, which is a close, not a split.
	if legs < 2 {
		return nil, fmt.Errorf("a group holding %d leg(s) cannot split one off", legs)
	}
	if fwd == nil || tp == nil {
		return nil, fmt.Errorf("no leg on transport %s to split", id)
	}

	port, err := host.splitGroupPort(rg.desc)
	if err != nil {
		return nil, err
	}

	// Stop striping onto the leg before telling the exit.
	rg.setLegStandbyByID(id, true)

	nonce, err := newRehomeNonce()
	if err != nil {
		rg.setLegStandbyByID(id, false)
		return nil, err
	}
	wait := legAckExpect(nonce)

	// In-band like re-home, so relays that do not know LegRehomePacket still forward it.
	chain := &rehomeLeg{fwd: fwd, tp: tp}
	if err := rg.writeLegControl(chain, nonce, port, rg.desc.DstPort(), routing.LegRehomeSplit, legControlInBand); err != nil {
		wait.cancel()
		rg.setLegStandbyByID(id, false)
		return nil, fmt.Errorf("send split request: %w", err)
	}
	globalMuxCounters.legSplitsSent.Add(1)

	flags, answered := wait.await(func() {
		if _, err := rg.splitFinish(host, id, port, reason); err != nil {
			rg.logger.WithError(err).Debug("Split: a late ack could not be followed")
		}
	})
	if !answered {
		rg.setLegStandbyByID(id, false)
		globalMuxCounters.legSplitsFailed.Add(1)
		// Name the far end and first hop, to place a silent split on a chain.
		far := rg.farEndPK()
		rg.logger.WithField("tp_id", tp.Entry.ID).
			WithField("far_end", far.String()).
			WithField("first_hop", tp.Remote().String()).
			WithField("direct", tp.Remote() == far).
			WithField("route_id", fwd.NextRouteID()).
			// Info, not Debug, since it names which chain went unanswered. Retries are paced, never per
			// tick.
			Infof("Split: no ack within %s; compare leg_controls_inband_received at the far end", legRehomeAckTimeout())
		return nil, fmt.Errorf("%w: no split ack from %s (first hop %s) within %s; the leg is left where it was",
			ErrRehomeNoAck, far, tp.Remote(), legRehomeAckTimeout())
	}
	if !legAckPositive(flags) {
		rg.setLegStandbyByID(id, false)
		globalMuxCounters.legSplitsFailed.Add(1)
		return nil, fmt.Errorf("%w: peer %s refused the split; the leg is left where it was",
			ErrRehomeNoAck, rg.farEndPK())
	}
	return rg.splitFinish(host, id, port, reason)
}

// splitFinish moves the initiator's end of the leg on transport id into its own
// standby group, once the peer has acked the split.
func (rg *RouteGroup) splitFinish(host legSplitHost, id uuid.UUID, port routing.Port, reason string) (*RouteGroup, error) {
	globalMuxCounters.legSplitsAcked.Add(1)

	// The wait was long enough for a prune to have removed the leg.
	if rg.releasableLegIndex(id) < 0 {
		globalMuxCounters.legSplitsFailed.Add(1)
		return nil, fmt.Errorf("the leg on transport %s is gone; nothing to split", id)
	}
	ns, err := rg.adoptSplitLeg(id, port, rg.desc.DstPort(), reason)
	if err != nil {
		globalMuxCounters.legSplitsFailed.Add(1)
		return nil, err
	}
	if err := host.registerSplitGroup(ns); err != nil {
		globalMuxCounters.legSplitsFailed.Add(1)
		go ns.Close() //nolint:errcheck // it owns the leg and nobody else knows it
		return nil, fmt.Errorf("register the split-out standby group: %w", err)
	}
	return ns, nil
}

// adoptSplitLeg moves the leg on id to a new standby group on port, rolling back on failure.
// Both edges use it.
func (rg *RouteGroup) adoptSplitLeg(id uuid.UUID, srcPort, dstPort routing.Port, reason string) (*RouteGroup, error) {
	leg, err := rg.detachLegForRehome(id, reason)
	if err != nil {
		return nil, err
	}
	ns := rg.newSplitGroup(srcPort, dstPort)
	if _, err := ns.adoptRehomedLeg(leg, reason, false); err != nil {
		// The chain is nobody's for an instant; give it back rather than
		// stranding a live route with no owner.
		if _, rerr := rg.adoptRehomedLeg(leg, reason+" (split rolled back)", false); rerr != nil {
			rg.logger.WithError(rerr).Warn("Split: the leg could not be rolled back into its group")
		}
		if cerr := ns.Close(); cerr != nil {
			rg.logger.WithError(cerr).Debug("Split: closing the group that never took the chain")
		}
		return nil, fmt.Errorf("hand the chain to the standby group: %w", err)
	}
	return ns, nil
}

// newSplitGroup builds the standby group a split leg becomes. It never handshakes, so it
// inherits the mux shape from its parent on both edges.
func (rg *RouteGroup) newSplitGroup(srcPort, dstPort routing.Port) *RouteGroup {
	desc := routing.NewRouteDescriptor(rg.desc.SrcPK(), rg.desc.DstPK(), srcPort, dstPort)
	ns := NewRouteGroup(rg.cfg, rg.rt, desc, nil)
	ns.initiator = rg.initiator
	ns.localPK = rg.localPK
	ns.muxEvents = rg.muxEvents
	ns.rehomeHost = rg.rehomeHost
	ns.SetAppName(rg.AppName())
	ns.legReserve = true
	// A chain returned to the pool is a standby tunnel. An empty accept-side role stays empty.
	if rg.TunnelRole() == tunnelRoleActive {
		ns.SetTunnelRole(tunnelRoleStandby)
	} else {
		ns.SetTunnelRole(rg.TunnelRole())
	}
	ns.mux = newRouteMux(ns.logger, rg.mux.sackEnabled)
	ns.mux.knobHolder = ns.knobHolder
	ns.mux.legRehomeEnabled = rg.mux.legRehomeEnabled
	ns.mux.deliveryCRC = rg.mux.deliveryCRC
	ns.mux.onDeliveryCorrupt = ns.closeCorrupt
	ns.mux.groupPort = desc.SrcPort()
	ns.mux.SetLegLatencyFn(ns.legEndToEndLatencyMs)
	ns.mux.SetForwardRehomeFn(ns.noteForwardRehome)
	ns.handshakeProcessedOnce.Do(func() { close(ns.handshakeProcessed) })
	ns.noteMuxEvent(MuxEvent{Event: MuxEventGroupCreated, By: MuxByLocal, LegIndex: -1,
		Reason: fmt.Sprintf("standby group split out of :%d, holding that group's chain", rg.desc.DstPort())})
	ns.startOffServiceLoops()
	return ns
}

// acceptSplit is the exit half of a split. Like acceptRehome it never errors, and a failed
// split is refused.
func (rg *RouteGroup) acceptSplit(routeID routing.RouteID, nonce uint64, srcPort, dstPort routing.Port,
	dialect legControlDialect) {
	globalMuxCounters.legSplitsReceived.Add(1)
	id, via := rg.legChainByConsumeRule(routeID)
	err := rg.splitAllowed(srcPort, dstPort)
	if err == nil && id == uuid.Nil {
		err = fmt.Errorf("no leg holds consume rule %d", routeID)
	}
	var ns *RouteGroup
	reason := fmt.Sprintf("split out of :%d", rg.desc.DstPort())
	if err == nil {
		rg.setLegStandbyByID(id, true)
		// The initiator's ports are ITS ports; the new group on this side is
		// their mirror, exactly as rehomeTarget mirrors a re-home's.
		ns, err = rg.adoptSplitLeg(id, dstPort, srcPort, reason)
	}
	if err == nil {
		err = rg.rehomeHost.(legSplitHost).registerSplitGroup(ns) //nolint:errcheck,forcetypeassert // splitAllowed proved the type
		if err != nil {
			go ns.Close() //nolint:errcheck // it owns the leg and nobody else knows it
		}
	}
	if err != nil {
		globalMuxCounters.legSplitsFailed.Add(1)
		rg.setLegStandbyByID(id, false)
		rg.logger.WithError(err).Debug("Split refused")
		if via != nil {
			rg.replyRehomeOn(via, nonce, srcPort, dstPort, routing.LegRehomeRefused|routing.LegRehomeSplit, dialect)
		}
		return
	}
	// The ack rides the new group's leg but is sealed by this group, since the initiator has not
	// moved its end yet.
	rg.replyRehomeOn(ns.firstLeg(), nonce, srcPort, dstPort,
		routing.LegRehomeAck|routing.LegRehomeSplit, dialect)
	rg.logger.Infof("Split the leg on %s out of :%d into standby group :%d (peer :%d)", id, rg.desc.DstPort(), ns.desc.SrcPort(), ns.desc.DstPort())
}

// splitAllowed checks the mux negotiated the capability, the host can register the group and
// the mirrored descriptor is free.
func (rg *RouteGroup) splitAllowed(srcPort, dstPort routing.Port) error {
	if rg.mux == nil || !rg.mux.legRehomeEnabled {
		return ErrSplitUnsupported
	}
	if rg.rehomeHost == nil {
		return errors.New("this route group is not registered with a router")
	}
	if _, ok := rg.rehomeHost.(legSplitHost); !ok {
		return ErrSplitUnsupported
	}
	desc := routing.NewRouteDescriptor(rg.desc.SrcPK(), rg.desc.DstPK(), dstPort, srcPort)
	if other := rg.rehomeHost.rehomeGroupFor(desc); other != nil {
		return fmt.Errorf("a route group already holds %s", desc.String())
	}
	return nil
}

// splitOnRelease reports whether the pool arbiter's release should try to hand
// the chain back to the pool before closing it.
func (rg *RouteGroup) splitOnRelease() bool { return rg.knBool(routersettings.LegSplitOnRelease) }
