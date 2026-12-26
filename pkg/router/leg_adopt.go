// Package router pkg/router/leg_adopt.go c2-net-routing
//
// Leg adoption turns a leg reserve back into a stream tunnel. Both edges re-point its
// consume rule (routing.LegRehomeAdopt) and handshake it like a fresh dial.
package router

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// ErrAdoptUnsupported means there is no such reserve, no CapLegRehome, or not exactly one
// chain.
var ErrAdoptUnsupported = fmt.Errorf("%w: leg reserve adoption unavailable", ErrRehomeUnsupported)

// legAdoptHost is what the exit needs from the router to finish an adoption.
type legAdoptHost interface {
	acceptAdoptedChain(reserve *RouteGroup, rules routing.EdgeRules)
}

// acceptAdoptedChain runs the responder handshake on its own goroutine and sends the conn to
// r.adopted. Never use r.accept, whose serial loop one stalled handshake blocks.
func (r *router) acceptAdoptedChain(reserve *RouteGroup, rules routing.EdgeRules) {
	r.dropGroupIfHeld(reserve)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*handshakeAwaitTimeout)
		defer cancel()
		nsConf := noise.Config{
			LocalPK:   r.conf.PubKey,
			LocalSK:   r.conf.SecKey,
			RemotePK:  rules.Desc.SrcPK(),
			Initiator: false,
		}
		nrg, err := r.saveRouteGroupRules(ctx, rules, nsConf, "", "", r.isDatagramPort(rules.Desc.DstPort()))
		if err != nil {
			r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
			r.logger.WithError(err).Infof("Adopted leg reserve on %s never completed its handshake; dropped", rules.Desc.String())
			return
		}
		nrg.rg.startOffServiceLoops()
		select {
		case r.adopted <- nrg:
		case <-r.done:
			_ = nrg.Close() //nolint:errcheck,gosec
		}
	}()
}

// dropGroupIfHeld removes rg from the descriptor map, but only if the entry is
// still rg: a group that took its descriptor meanwhile is left alone.
func (r *router) dropGroupIfHeld(rg *RouteGroup) {
	r.mx.Lock()
	defer r.mx.Unlock()
	if nrg, ok := r.rgsNs[rg.desc]; ok && nrg != nil && nrg.rg == rg {
		delete(r.rgsNs, rg.desc)
	}
}

// legReserveFor finds the live reserve toward peer with far-end port. A named app only gets
// its own.
func (r *router) legReserveFor(peer cipher.PubKey, port routing.Port, app string) *RouteGroup {
	r.mx.Lock()
	defer r.mx.Unlock()
	for _, nrg := range r.rgsNs {
		if nrg == nil || nrg.rg == nil || !nrg.rg.legReserve || nrg.rg.isClosed() {
			continue
		}
		if nrg.rg.farEndPK() == peer && nrg.rg.farEndPort() == port &&
			(app == "" || nrg.rg.AppName() == app) {
			return nrg.rg
		}
	}
	return nil
}

// farEndPort is the port on the far end of this group's descriptor.
func (rg *RouteGroup) farEndPort() routing.Port {
	if rg.desc.SrcPK() == rg.farEndPK() {
		return rg.desc.SrcPort()
	}
	return rg.desc.DstPort()
}

// adoptDesc is the tunnel descriptor this reserve's chain takes on this side, with the far
// end on farPort.
func (rg *RouteGroup) adoptDesc(localPort, farPort routing.Port) routing.RouteDescriptor {
	if rg.desc.SrcPK() == rg.farEndPK() {
		return routing.NewRouteDescriptor(rg.desc.SrcPK(), rg.desc.DstPK(), farPort, localPort)
	}
	return routing.NewRouteDescriptor(rg.desc.SrcPK(), rg.desc.DstPK(), localPort, farPort)
}

// adoptLegReserve is the initiator half of DialRoutes with opts.AdoptReservePort.
func (r *router) adoptLegReserve(ctx context.Context, log *logging.Logger, rPK cipher.PubKey,
	lPort, rPort routing.Port, opts *DialOptions) (net.Conn, error) {
	reserve := r.legReserveFor(rPK, opts.AdoptReservePort, opts.AppName)
	if reserve == nil {
		return nil, fmt.Errorf("%w: no leg reserve to %s on port %d", ErrAdoptUnsupported, rPK, opts.AdoptReservePort)
	}
	desc := reserve.adoptDesc(lPort, rPort)
	if other := r.rehomeGroupFor(desc); other != nil {
		return nil, fmt.Errorf("a route group already holds %s", desc.String())
	}
	leg, err := reserve.requestAdopt(desc)
	if err != nil {
		return nil, err
	}
	// The chain is no longer the reserve's at either end; the legless reserve
	// goes, as a consumed standby does after a re-home.
	r.dropGroupIfHeld(reserve)
	reserve.noteTunnelAdopted(lPort)
	go func() {
		if err := reserve.Close(); err != nil {
			reserve.logger.WithError(err).Debug("Adopt: closing the emptied leg reserve")
		}
	}()

	rules, err := adoptedEdgeRules(r.rt, leg, desc)
	if err != nil {
		return nil, err
	}
	nsConf := noise.Config{
		LocalPK:   r.conf.PubKey,
		LocalSK:   r.conf.SecKey,
		RemotePK:  rPK,
		Initiator: true,
	}
	nrg, err := r.saveRouteGroupRules(ctx, rules, nsConf, opts.AppName, opts.TunnelRole, false)
	if err != nil {
		r.rt.DelRules([]routing.RouteID{rules.Forward.KeyRouteID(), rules.Reverse.KeyRouteID()})
		return nil, fmt.Errorf("adopted leg reserve: %w", err)
	}
	opts.note("adopted leg reserve :%d (first hop %s) as a tunnel; no route setup", opts.AdoptReservePort, leg.tp.Remote())
	log.WithField("first_hop", leg.tp.Remote().String()).
		Infof("Adopted leg reserve :%d as tunnel :%d -> %s:%d", opts.AdoptReservePort, lPort, rPK, rPort)
	forwardDesc := routing.NewRouteDescriptor(r.conf.PubKey, rPK, lPort, rPort)
	return r.finishDial(log, nrg, rules, leg.hops, nil, forwardDesc, opts, rPK, lPort, rPort), nil
}

// adoptedEdgeRules re-points a detached chain's two edge rules at desc and
// saves them. SaveRule replaces by key, so the chain keeps its route IDs.
func adoptedEdgeRules(rt routing.Table, leg *rehomeLeg, desc routing.RouteDescriptor) (routing.EdgeRules, error) {
	fwd, err := rehomeForwardRule(leg.fwd, desc)
	if err != nil {
		return routing.EdgeRules{}, err
	}
	rvs, err := rehomeConsumeRule(leg.rvs, desc)
	if err != nil {
		return routing.EdgeRules{}, err
	}
	if err := rt.SaveRule(rvs); err != nil {
		return routing.EdgeRules{}, fmt.Errorf("save the adopted consume rule: %w", err)
	}
	if err := rt.SaveRule(fwd); err != nil {
		return routing.EdgeRules{}, fmt.Errorf("save the adopted forward rule: %w", err)
	}
	return routing.EdgeRules{Desc: desc, Forward: fwd, Reverse: rvs}, nil
}

// requestAdopt asks the exit to take the chain as desc and then detaches it. On failure the
// reserve is unchanged.
func (rg *RouteGroup) requestAdopt(desc routing.RouteDescriptor) (*rehomeLeg, error) {
	fwd, tp, err := rg.adoptableChain()
	if err != nil {
		return nil, err
	}
	nonce, err := newRehomeNonce()
	if err != nil {
		return nil, err
	}
	wait := legAckExpect(nonce)

	chain := &rehomeLeg{fwd: fwd, tp: tp}
	if err := rg.writeLegControl(chain, nonce, desc.SrcPort(), desc.DstPort(), routing.LegRehomeAdopt, legControlInBand); err != nil {
		wait.cancel()
		return nil, fmt.Errorf("send adopt request: %w", err)
	}
	// The dial that asked is gone by the time of a late ack. Closing the reserve
	// sends a close down the chain, which ends the tunnel the peer made of it.
	flags, answered := wait.await(func() {
		if err := rg.Close(); err != nil {
			rg.logger.WithError(err).Debug("Adopt: closing the reserve after a late ack")
		}
	})
	if !answered {
		rg.logger.WithField("tp_id", tp.Entry.ID).
			WithField("far_end", rg.farEndPK().String()).
			WithField("first_hop", tp.Remote().String()).
			Infof("Adopt: no ack within %s; the leg reserve is left as it was", legRehomeAckTimeout())
		return nil, fmt.Errorf("%w: no adopt ack from %s within %s; the leg reserve is left as it was",
			ErrRehomeNoAck, rg.farEndPK(), legRehomeAckTimeout())
	}
	if !legAckPositive(flags) {
		return nil, fmt.Errorf("%w: peer %s refused to adopt the leg reserve", ErrRehomeNoAck, rg.farEndPK())
	}
	return rg.detachLegForRehome(tp.Entry.ID, fmt.Sprintf("adopted as tunnel :%d", desc.DstPort()))
}

// adoptableChain is the reserve's one chain, or why it has none to give.
func (rg *RouteGroup) adoptableChain() (routing.Rule, *transport.ManagedTransport, error) {
	if !rg.legReserve {
		return nil, nil, errors.New("only a leg reserve can be adopted as a tunnel")
	}
	if rg.mux == nil || !rg.mux.legRehomeEnabled {
		return nil, nil, ErrAdoptUnsupported
	}
	rg.mu.Lock()
	defer rg.mu.Unlock()
	if len(rg.legs) != 1 || rg.legs[0].fwd == nil || rg.legs[0].tp == nil {
		return nil, nil, fmt.Errorf("%w: the leg reserve holds %d chains", ErrAdoptUnsupported, len(rg.legs))
	}
	return rg.legs[0].fwd, rg.legs[0].tp, nil
}

// acceptAdopt is the exit half. It never errors, so a failed adoption is refused and the
// reserve stays.
func (rg *RouteGroup) acceptAdopt(routeID routing.RouteID, nonce uint64, srcPort, dstPort routing.Port,
	dialect legControlDialect) {
	id, via := rg.legChainByConsumeRule(routeID)
	// The ports are the SENDER's, mirrored onto this side's PK pair.
	desc := routing.NewRouteDescriptor(rg.desc.SrcPK(), rg.desc.DstPK(), dstPort, srcPort)
	host, err := rg.adoptAllowed(via, desc)
	var leg *rehomeLeg
	var rules routing.EdgeRules
	reason := fmt.Sprintf("adopted as tunnel :%d", desc.DstPort())
	if err == nil {
		leg, err = rg.detachLegForRehome(id, reason)
	}
	if err == nil {
		if rules, err = adoptedEdgeRules(rg.rt, leg, desc); err != nil {
			if _, rerr := rg.adoptRehomedLeg(leg, reason+" (rolled back)", false); rerr != nil {
				rg.logger.WithError(rerr).Warn("Adopt: the chain could not be rolled back into its reserve")
			}
		}
	}
	if err != nil {
		rg.logger.WithError(err).Debug("Adopt refused")
		if via != nil {
			rg.replyRehomeOn(via, nonce, srcPort, dstPort, routing.LegRehomeRefused|routing.LegRehomeAdopt, dialect)
		}
		return
	}
	// Sealed by the reserve: at the initiator the chain is still the
	// reserve's when the ack lands. The rewrite left the next hop alone.
	rg.replyRehomeOn(leg, nonce, srcPort, dstPort, routing.LegRehomeAck|routing.LegRehomeAdopt, dialect)
	host.acceptAdoptedChain(rg, rules)
	rg.noteTunnelAdopted(desc.DstPort())
	rg.logger.Infof("Adopted leg reserve :%d as tunnel %s; handing it to the accept path", rg.desc.DstPort(), desc.String())
	go func() {
		if err := rg.Close(); err != nil {
			rg.logger.WithError(err).Debug("Adopt: closing the emptied leg reserve")
		}
	}()
}

// adoptAllowed checks for a one-chain reserve with the capability on a capable host, with
// desc unused.
func (rg *RouteGroup) adoptAllowed(via *rehomeLeg, desc routing.RouteDescriptor) (legAdoptHost, error) {
	if _, _, err := rg.adoptableChain(); err != nil {
		return nil, err
	}
	if via == nil {
		return nil, errors.New("no leg holds the request's consume rule")
	}
	host, ok := rg.rehomeHost.(legAdoptHost)
	if !ok || host == nil {
		return nil, ErrAdoptUnsupported
	}
	if other := rg.rehomeHost.rehomeGroupFor(desc); other != nil {
		return nil, fmt.Errorf("a route group already holds %s", desc.String())
	}
	return host, nil
}

// noteTunnelAdopted names the close reason. It is not tunnel_consumed, since the app would
// read that shared local port as its own tunnel leaving.
func (rg *RouteGroup) noteTunnelAdopted(port routing.Port) {
	rg.setCloseReason(fmt.Sprintf("leg reserve adopted: its chain is now tunnel :%d", port))
}
