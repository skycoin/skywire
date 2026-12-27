// Package router pkg/router/router_packet.go c2-net-routing
// router_packet.go contains all packet handling logic.
package router

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/skycoin/skywire/pkg/routing"
)

var (
	errRouteDescNotExist    = errors.New("route descriptor does not exist")
	errNilNoiseRG           = errors.New("noiseRouteGroup is nil")
	errNilInitRG            = errors.New("initializing RouteGroup is nil")
	errMalformedClosePacket = errors.New("close packet has empty payload")
)

// closeCodeFromPacket extracts the close code safely. A peer controls payload length, and
// a panic here would take down all routing.
func closeCodeFromPacket(packet routing.Packet) (routing.CloseCode, error) {
	payload := packet.Payload()
	if len(payload) == 0 {
		return 0, errMalformedClosePacket
	}
	return routing.CloseCode(payload[0]), nil
}

func (r *router) handleTransportPacket(ctx context.Context, packet routing.Packet) error {
	if err := packet.ValidatePayloadSize(); err != nil {
		return err
	}
	switch packet.Type() {
	case routing.DataPacket, routing.HandshakePacket:
		return r.handleDataHandshakePacket(ctx, packet)
	case routing.ClosePacket:
		return r.handleClosePacket(ctx, packet)
	case routing.KeepAlivePacket:
		return r.handleKeepAlivePacket(ctx, packet)
	case routing.PingPacket:
		return r.dispatchToRouteGroup(ctx, packet)
	case routing.PongPacket:
		return r.dispatchToRouteGroup(ctx, packet)
	case routing.ErrorPacket:
		return r.dispatchToRouteGroup(ctx, packet)
	case routing.SACKPacket:
		return r.handleSACKRouterPacket(ctx, packet)
	case routing.RepairPacket:
		// FEC repair symbol (#4270): routed like data, or repair never reaches the receiver.
		return r.dispatchToRouteGroup(ctx, packet)
	case routing.LegStatePacket:
		// CapLegState signal: routed like data, or intermediaries drop it as unknown (#4297).
		return r.dispatchToRouteGroup(ctx, packet)
	case routing.DatagramPacket:
		return r.handleDatagramPacket(ctx, packet)
	case routing.DirectionPacket:
		// CapUniDir direction pin, routed by route ID to handleDirectionPacket.
		return r.dispatchToRouteGroup(ctx, packet)
	case routing.LegRehomePacket:
		// CapLegRehome frames are routed by route ID, or each hop drops them and every re-home
		// dials a fresh chain (#4297).
		return r.dispatchToRouteGroup(ctx, packet)
	case routing.TransportPingPacket, routing.TransportPongPacket,
		routing.CascadeSetupPacket, routing.CascadeAckPacket, routing.DHTPacket,
		routing.SetupRPCPacket, routing.VisorRPCPacket, routing.SkynetForwardPacket,
		routing.AppDirectPacket, routing.TransportBwProbePacket, routing.TransportBwAckPacket:
		// ManagedTransport.readLoop intercepts these. Reaching here means it has no handler, so
		// count the type.
		r.intake.noteControl(packet.Type())
		r.logger.WithField("type", packet.Type().String()).
			Warn("Control-plane packet reached router (should be handled at transport layer)")
		return nil
	default:
		r.intake.noteUnknown(packet.Type())
		return fmt.Errorf("%w: %s (routeID=%d)", ErrUnknownPacketType, packet.Type(), packet.RouteID())
	}
}

// noteLegRehomeDrop records where a re-home or split frame stopped, since the initiator
// otherwise only sees "no ack".
func (r *router) noteLegRehomeDrop(packet routing.Packet, rule routing.Rule, reason string) {
	if r.logger == nil || packet.Type() != routing.LegRehomePacket {
		return
	}
	ruleType := "none"
	if rule != nil {
		ruleType = rule.Type().String()
	}
	var flags byte
	if _, _, _, f, ok := packet.LegRehomeFields(); ok {
		flags = f
	}
	r.logger.WithField("route_id", packet.RouteID()).
		WithField("rule_type", ruleType).
		WithField("flags", flags).
		WithField("split", flags&routing.LegRehomeSplit != 0).
		Debugf("Dropped a leg re-home frame: %s", reason)
}

// dispatchToRouteGroup handles rule lookup, forwarding or delivery for ping, pong, error
// and similar packets.
func (r *router) dispatchToRouteGroup(ctx context.Context, packet routing.Packet) error {
	rule, err := r.GetRule(packet.RouteID())
	if err != nil {
		r.noteLegRehomeDrop(packet, nil, "no rule for its route ID at this hop")
		// Include route ID and packet type, or multihop setup failures cannot be diagnosed.
		return fmt.Errorf("%w (routeID=%d, pktType=%s)", err, packet.RouteID(), packet.Type())
	}

	// Forward/intermediary rules get forwarded
	if rt := rule.Type(); rt == routing.RuleForward || rt == routing.RuleIntermediary {
		return r.forwardPacket(ctx, packet, rule)
	}

	// Look up the route group for this descriptor
	desc := rule.RouteDescriptor()

	// Try noise-wrapped route group first (fully initialized)
	if nrg, ok := r.noiseRouteGroup(desc); ok {
		if nrg == nil {
			return errNilNoiseRG
		}
		return nrg.handlePacket(packet)
	}

	// Try raw route group (still initializing, e.g., handshake in progress)
	if rg, ok := r.initializingRouteGroup(desc); ok {
		if rg == nil {
			return errNilInitRG
		}
		return rg.handlePacket(packet)
	}

	// The group is not registered yet, so park the frame or the noise handshake stalls
	// (router_pending.go).
	if r.pending.park(desc, packet, time.Now()) {
		return nil
	}
	r.noteLegRehomeDrop(packet, rule, "no route group holds "+desc.String())
	return errRouteDescNotExist
}

// handleDataHandshakePacket is dispatchToRouteGroup for data and handshake packets.
func (r *router) handleDataHandshakePacket(ctx context.Context, packet routing.Packet) error {
	return r.dispatchToRouteGroup(ctx, packet)
}

// handleDatagramPacket routes a faithful-UDP packet (#2607). Unlike
// dispatchToRouteGroup it never parks, since datagrams tolerate loss.
func (r *router) handleDatagramPacket(ctx context.Context, packet routing.Packet) error {
	rule, err := r.GetRule(packet.RouteID())
	if err != nil {
		return fmt.Errorf("%w (routeID=%d, pktType=%s)", err, packet.RouteID(), packet.Type())
	}

	// Forward/intermediary rules relay the datagram to the next hop.
	if rt := rule.Type(); rt == routing.RuleForward || rt == routing.RuleIntermediary {
		return r.forwardPacket(ctx, packet, rule)
	}

	// Consume rule: deliver to the local datagram route group.
	desc := rule.RouteDescriptor()
	dg, ok := r.datagramRouteGroup(desc)
	if !ok || dg == nil {
		// No group registered (yet, or already torn down). Drop — faithful
		// UDP tolerates loss; parking/retransmit would violate the semantics.
		r.logger.WithField("desc", desc.String()).
			Debug("DatagramPacket for unregistered route group, dropping")
		return nil
	}

	if err := dg.Handle(packet); err != nil {
		// A closed group means the route should be torn down; de-register so
		// subsequent datagrams take the fast drop path above.
		if errors.Is(err, io.ErrClosedPipe) {
			r.removeDatagramRouteGroup(desc)
			return nil
		}
		return err
	}
	return nil
}

func (r *router) handleClosePacket(ctx context.Context, packet routing.Packet) error {
	routeID := packet.RouteID()

	rule, err := r.GetRule(routeID)
	if err != nil {
		return err
	}

	if t := rule.Type(); t == routing.RuleIntermediary {
		// Intermediary: reclaim this hop's rule and forward the close, for both close codes.
		defer func() {
			r.rt.DelRules([]routing.RouteID{routeID})
		}()
		return r.forwardPacket(ctx, packet, rule)
	}

	// Endpoint (consume rule).
	desc := rule.RouteDescriptor()
	if r.closeEarlyKeep(desc, packet) {
		return nil
	}
	nrg, ok := r.noiseRouteGroup(desc)
	if !ok {
		r.rt.DelRules([]routing.RouteID{routeID})
		return errRouteDescNotExist
	}
	if nrg == nil {
		r.rt.DelRules([]routing.RouteID{routeID})
		r.removeNoiseRouteGroup(desc)
		return errNilNoiseRG
	}

	closeCode, err := closeCodeFromPacket(packet)
	if err != nil {
		r.rt.DelRules([]routing.RouteID{routeID})
		return err
	}

	// CloseLegRetired prunes only this leg. If it was the last, fall through to a full close.
	if closeCode == routing.CloseLegRetired {
		if nrg.pruneLegByConsumeRule(routeID) {
			return nil
		}
	}

	if closeCode == routing.CloseRequested && nrg.rg.closeHoldStart(routeID, func() {
		if err := r.closeRouteGroup(nrg, desc, routeID, closeCode); err != nil {
			r.logger.WithError(err).Debug("Closing a route group after its last leg closed")
		}
	}) {
		return nil
	}
	return r.closeRouteGroup(nrg, desc, routeID, closeCode)
}

// closeRouteGroup ends a group that the peer closed and forgets it.
func (r *router) closeRouteGroup(nrg *NoiseRouteGroup, desc routing.RouteDescriptor, routeID routing.RouteID, closeCode routing.CloseCode) error {
	defer func() {
		r.rt.DelRules([]routing.RouteID{routeID})
	}()
	defer r.removeNoiseRouteGroup(desc)
	// Reap the faithful-UDP sibling (if any) with the reliable route (#2607).
	defer r.closeDatagramSibling(desc)

	if nrg.isClosed() {
		return io.ErrClosedPipe
	}

	if err := nrg.handlePacket(routing.MakeClosePacket(routeID, closeCode)); err != nil {
		return fmt.Errorf("error handling close packet with code %d by noise route group with descriptor %s: %v",
			closeCode, &desc, err)
	}

	return nil
}

func (r *router) handleKeepAlivePacket(ctx context.Context, packet routing.Packet) error {
	rule, err := r.GetRule(packet.RouteID())
	if err != nil {
		return err
	}

	// Propagate only for intermediary rules
	if t := rule.Type(); t == routing.RuleIntermediary {
		return r.forwardPacket(ctx, packet, rule)
	}

	// Consume rule — activity already updated by GetRule
	return nil
}

func (r *router) handleSACKRouterPacket(ctx context.Context, packet routing.Packet) error {
	rule, err := r.GetRule(packet.RouteID())
	if err != nil {
		return err
	}

	if rt := rule.Type(); rt == routing.RuleForward || rt == routing.RuleIntermediary {
		return r.forwardPacket(ctx, packet, rule)
	}

	desc := rule.RouteDescriptor()
	nrg, ok := r.noiseRouteGroup(desc)
	if !ok || nrg == nil {
		return nil // SACK for unknown route, ignore silently
	}

	return nrg.handlePacket(packet)
}

// GetRule fetches a rule and updates its activity.
func (r *router) GetRule(routeID routing.RouteID) (routing.Rule, error) {
	rule, err := r.rt.Rule(routeID)
	if err != nil {
		return nil, fmt.Errorf("routing table: %w", err)
	}

	if rule == nil {
		return nil, errors.New("unknown route ID")
	}

	// update the rule activity
	if err := r.rt.UpdateActivity(routeID); err != nil {
		return nil, fmt.Errorf("error updating activity of rule %d: %w", routeID, err)
	}

	return rule, nil
}

// UpdateRuleActivity updates the activity of a rule.
func (r *router) UpdateRuleActivity(routeID routing.RouteID) error {
	return r.rt.UpdateActivity(routeID)
}

// forwardPacket reconstructs a packet with the next-hop route ID and writes it
// to the appropriate transport.
func (r *router) forwardPacket(ctx context.Context, packet routing.Packet, rule routing.Rule) error {
	tp := r.tm.Transport(rule.NextTransportID())
	if tp == nil {
		r.noteLegRehomeDrop(packet, rule, "next-hop transport "+rule.NextTransportID().String()+" is gone")
		return fmt.Errorf("transport %s not found for next-hop routing", rule.NextTransportID())
	}

	var p routing.Packet

	switch packet.Type() {
	case routing.DataPacket:
		var err error
		p, err = routing.MakeDataPacket(rule.NextRouteID(), packet.Payload())
		if err != nil {
			return err
		}
	case routing.HandshakePacket:
		p = routing.MakeHandshakePacketRaw(rule.NextRouteID(), packet.Payload())
	case routing.KeepAlivePacket:
		p = routing.MakeKeepAlivePacket(rule.NextRouteID())
	case routing.ClosePacket:
		closeCode, err := closeCodeFromPacket(packet)
		if err != nil {
			return err
		}
		p = routing.MakeClosePacket(rule.NextRouteID(), closeCode)
	case routing.PingPacket:
		timestamp := int64(binary.BigEndian.Uint64(packet[routing.PacketPayloadOffset:]))    //nolint:gosec
		throughput := int64(binary.BigEndian.Uint64(packet[routing.PacketPayloadOffset+8:])) //nolint:gosec
		p = routing.MakePingPacket(rule.NextRouteID(), timestamp, throughput)
	case routing.PongPacket:
		timestamp := int64(binary.BigEndian.Uint64(packet[routing.PacketPayloadOffset:])) //nolint:gosec
		p = routing.MakePongPacket(rule.NextRouteID(), timestamp)
	case routing.ErrorPacket:
		var err error
		p, err = routing.MakeErrorPacket(rule.NextRouteID(), packet.Payload())
		if err != nil {
			return err
		}
	case routing.SACKPacket:
		// Unchanged, or the duplicate report behind the bitmap would be lost.
		p = packet.WithRouteID(rule.NextRouteID())
	case routing.DirectionPacket:
		p = packet.WithRouteID(rule.NextRouteID())
	case routing.DatagramPacket:
		// Faithful-UDP relay (#2607): re-stamp the route ID and pass the sealed payload through.
		var err error
		p, err = routing.MakeDatagramPacket(rule.NextRouteID(), packet.Payload())
		if err != nil {
			return err
		}
	case routing.RepairPacket:
		// FEC repair (#4270): re-stamp and pass through, or multihop legs lose every repair.
		var err error
		p, err = routing.MakeRepairPacket(rule.NextRouteID(), packet.RepairBlockID(), packet.RepairIndex(), packet.RepairSymLen(), packet.RepairSymbol())
		if err != nil {
			return err
		}
	case routing.LegStatePacket:
		// CapLegState: re-stamp and pass the state byte through (#4297).
		p = routing.MakeLegStatePacket(rule.NextRouteID(), packet.LegStateStandby())
	case routing.LegRehomePacket:
		// Leg re-home: re-stamp and pass nonce, ports and flags through uninterpreted.
		nonce, srcPort, dstPort, flags, ok := packet.LegRehomeFields()
		if !ok {
			r.noteLegRehomeDrop(packet, rule, "malformed payload")
			return fmt.Errorf("malformed leg re-home packet (routeID=%d)", packet.RouteID())
		}
		if flags&routing.LegRehomeSplit != 0 {
			globalMuxCounters.legSplitsForwarded.Add(1)
		} else {
			globalMuxCounters.legRehomesForwarded.Add(1)
		}
		p = routing.MakeLegRehomePacket(rule.NextRouteID(), nonce, srcPort, dstPort, flags)
	default:
		return fmt.Errorf("packet of type %s can't be forwarded", packet.Type())
	}

	// A canceled serve context means the router is going away; do not queue
	// work for a writer that is about to stop.
	if err := ctx.Err(); err != nil {
		return err
	}

	// Queue for the next hop. Writing here would block the single inbound loop
	// (router_forward.go).
	r.forwardWrite(tp, p, rule.KeyRouteID())

	return nil
}
