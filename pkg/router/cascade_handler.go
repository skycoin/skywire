// Package router pkg/router/cascade_handler.go c2-net-routing
//
// CascadeHandler processes cascade protocol messages on a visor.
// It handles CascadeSetupPacket and CascadeAckPacket arriving on
// route ID 0 of any transport.
package router

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// CascadeHandler processes cascade protocol messages arriving on any transport.
type CascadeHandler struct {
	setups      atomic.Int32 // setups being handled now
	log         *logging.Logger
	localPK     cipher.PubKey
	trustedRSNs map[cipher.PubKey]struct{}
	rt          routing.Table // for ReserveKeys and SaveRule
	tm          *transport.Manager

	// introduceRules creates/joins a route group from edge rules and notifies
	// the launcher (router.IntroduceRules). Called when an Install-phase hop is
	// marked as the responding destination edge (msg.IsEdge()). nil in contexts
	// without a router (e.g. the RSN, tests) — those fall back to SaveRule.
	introduceRules func(routing.EdgeRules) error

	// acks tracks in-flight relay operations (and, on the source visor,
	// source-driven sends) awaiting an ACK. Shared with the source-side
	// CascadeBuilder so its injected cascades' ACKs are delivered here.
	acks *ackRegistry

	// defaultTimeout is the per-hop timeout for waiting for a cascade ACK.
	defaultTimeout time.Duration

	// noTransit refuses cascade installs that would make this visor a transit
	// hop (routing.no_transit). Cascade reaches a transit hop over the wire,
	// so the guard belongs on that path only: ProcessLocalOrigin shares
	// processInstall to lay THIS visor's own rules as the source of its own
	// route, and refusing there would stop it originating routes at all.
	noTransit bool
	// transitPaused refuses them too while it reads true (metered mode).
	transitPaused *atomic.Bool
}

// SetNoTransit makes the handler refuse cascade installs that would make this
// visor an intermediate hop on another visor's route.
func (ch *CascadeHandler) SetNoTransit(v bool) { ch.noTransit = v }

// refusesTransit reports whether this install, arriving over the wire, would
// make this visor a transit hop it has been configured not to be. An EDGE
// install means the route ENDS here, which no_transit does not forbid.
func (ch *CascadeHandler) refusesTransit(msg *routing.CascadeSetup) bool {
	paused := ch.transitPaused != nil && ch.transitPaused.Load()
	return (ch.noTransit || paused) && !msg.Edge()
}

// NewCascadeHandler creates a new cascade handler. introduceRules is the
// router's IntroduceRules (creates a route group + notifies the launcher) and
// may be nil where no router is available (RSN, tests) — edge installs then
// fall back to plain rule saving.
func NewCascadeHandler(
	log *logging.Logger,
	localPK cipher.PubKey,
	trustedRSNPKs []cipher.PubKey,
	rt routing.Table,
	tm *transport.Manager,
	introduceRules func(routing.EdgeRules) error,
) *CascadeHandler {
	trusted := make(map[cipher.PubKey]struct{}, len(trustedRSNPKs))
	for _, pk := range trustedRSNPKs {
		trusted[pk] = struct{}{}
	}
	return &CascadeHandler{
		log:            log,
		localPK:        localPK,
		trustedRSNs:    trusted,
		rt:             rt,
		tm:             tm,
		introduceRules: introduceRules,
		acks:           newAckRegistry(),
		defaultTimeout: 10 * time.Second,
	}
}

// AckRegistry returns the handler's shared ack registry. The source-side
// CascadeBuilder is constructed against this registry so ACKs arriving on
// the visor's single registered cascade handler reach the builder's sends.
func (ch *CascadeHandler) AckRegistry() *ackRegistry {
	return ch.acks
}

// cascadeSetupsMax bounds the setups handled at once.
const cascadeSetupsMax = 256

// HandlePacket is the callback registered with the transport manager.
// It dispatches cascade packets to the appropriate handler.
func (ch *CascadeHandler) HandlePacket(p routing.Packet, sourceTp *transport.ManagedTransport) {
	switch p.Type() {
	case routing.CascadeSetupPacket:
		// A relayed setup waits for the next hop, and this runs on the read loop
		// of sourceTp, which may be what brings the answer.
		if ch.setups.Add(1) > cascadeSetupsMax {
			ch.setups.Add(-1)
			ch.log.Warn("Cascade: too many setups at once, dropping one")
			return
		}
		go func() {
			defer ch.setups.Add(-1)
			ch.handleSetup(p, sourceTp)
		}()
	case routing.CascadeAckPacket:
		ch.handleAck(p)
	}
}

func (ch *CascadeHandler) handleSetup(p routing.Packet, sourceTp *transport.ManagedTransport) {
	msg, err := routing.UnmarshalCascadeSetup(p.Payload())
	if err != nil {
		ch.log.WithError(err).Warn("Cascade: failed to unmarshal setup message")
		return
	}

	// Verify RSN is trusted.
	if _, ok := ch.trustedRSNs[msg.RSNPK]; !ok {
		ch.log.WithField("rsn_pk", msg.RSNPK).Warn("Cascade: untrusted RSN, rejecting")
		ch.sendErrorAck(sourceTp, msg.SessionID, msg.Phase, routing.ErrCascadeUntrustedRSN.Error())
		return
	}

	// Verify signature.
	if err := msg.Verify(ch.localPK); err != nil {
		ch.log.WithError(err).Warn("Cascade: signature verification failed")
		ch.sendErrorAck(sourceTp, msg.SessionID, msg.Phase, routing.ErrCascadeSigInvalid.Error())
		return
	}

	switch msg.Phase {
	case routing.CascadePhaseReserve:
		ch.handleReserve(msg, sourceTp)
	case routing.CascadePhaseInstall:
		ch.handleInstall(msg, sourceTp)
	default:
		ch.sendErrorAck(sourceTp, msg.SessionID, msg.Phase, "unknown phase")
	}
}

func (ch *CascadeHandler) handleReserve(msg *routing.CascadeSetup, sourceTp *transport.ManagedTransport) {
	ack, err := ch.processReserve(msg)
	if err != nil {
		ch.log.WithError(err).Warn("Cascade reserve failed")
		ch.sendErrorAck(sourceTp, msg.SessionID, msg.Phase, err.Error())
		return
	}
	ch.sendAck(sourceTp, ack)
}

// processReserve reserves this hop's route IDs and, for non-terminal hops,
// relays the inner payload to the next hop and prepends our IDs to the
// downstream ACK. It returns the ACK to send upstream. Shared by the wire path
// (handleReserve) and the source-origin path (ProcessLocalOrigin).
func (ch *CascadeHandler) processReserve(msg *routing.CascadeSetup) (*routing.CascadeAck, error) {
	// Reserve local route IDs.
	ids, err := ch.rt.ReserveKeys(int(msg.ReserveN))
	if err != nil {
		return nil, fmt.Errorf("reserve IDs: %w", err)
	}

	if msg.Terminal() {
		// Terminal hop — ACK with our reserved IDs.
		return &routing.CascadeAck{
			SessionID: msg.SessionID,
			Phase:     msg.Phase,
			RouteIDs:  ids,
		}, nil
	}

	// Relay to next hop and wait for ACK.
	downstreamAck, err := ch.relayAndWait(msg.RelayTpID, msg.SessionID, msg.Payload)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}

	// Prepend our IDs to the downstream ACK.
	downstreamAck.PrependRouteIDs(ids)
	return downstreamAck, nil
}

func (ch *CascadeHandler) handleInstall(msg *routing.CascadeSetup, sourceTp *transport.ManagedTransport) {
	// A non-edge install arriving over the wire is another visor asking this
	// one to forward for it. That is precisely transit. An edge install (this
	// visor is the route's responding destination) is not, and still applies.
	if ch.refusesTransit(msg) {
		ch.log.Debug("Refusing cascade install: this visor does not transit routes.")
		ch.sendErrorAck(sourceTp, msg.SessionID, msg.Phase, "visor does not transit routes")
		return
	}
	ack, err := ch.processInstall(msg)
	if err != nil {
		ch.log.WithError(err).Warn("Cascade install failed")
		ch.sendErrorAck(sourceTp, msg.SessionID, msg.Phase, err.Error())
		return
	}
	ch.sendAck(sourceTp, ack)
}

// processInstall saves this hop's rules and, for non-terminal hops, relays the
// inner payload to the next hop and returns the downstream ACK. Shared by the
// wire path (handleInstall) and the source-origin path (ProcessLocalOrigin).
func (ch *CascadeHandler) processInstall(msg *routing.CascadeSetup) (*routing.CascadeAck, error) {
	// Deserialize and install rules.
	rules, err := routing.DeserializeRules(msg.RuleData)
	if err != nil {
		return nil, fmt.Errorf("deserialize rules: %w", err)
	}

	if msg.Edge() && ch.introduceRules != nil {
		// Responding destination edge: create a route group (and notify the
		// launcher) rather than only installing forwarding rules — the
		// cascade equivalent of the legacy AddEdgeRules RPC. RuleData carries
		// [Forward, Reverse] (respEdge order); SerializeRules round-trips them.
		if len(rules) != 2 {
			return nil, fmt.Errorf("cascade edge install: expected 2 rules, got %d", len(rules))
		}
		edge := routing.EdgeRules{Desc: msg.EdgeDesc, Forward: rules[0], Reverse: rules[1]}
		if err := edge.Validate(); err != nil {
			return nil, fmt.Errorf("cascade edge install: %w", err)
		}
		if err := ch.introduceRules(edge); err != nil {
			return nil, fmt.Errorf("introduce edge rules: %w", err)
		}
	} else {
		for _, rule := range rules {
			if err := ch.rt.SaveRule(rule); err != nil {
				return nil, fmt.Errorf("save rule: %w", err)
			}
		}
	}

	if msg.Terminal() {
		return &routing.CascadeAck{
			SessionID: msg.SessionID,
			Phase:     msg.Phase,
		}, nil
	}

	// Relay to next hop.
	downstreamAck, err := ch.relayAndWait(msg.RelayTpID, msg.SessionID, msg.Payload)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}

	return downstreamAck, nil
}

// ProcessLocalOrigin processes a cascade layer addressed to THIS visor as the
// route's origin (source). Unlike handleSetup, the origin has no upstream
// transport to ACK back on: it verifies the RSN signature against our own PK,
// performs the reserve/install locally, relays the inner payload to the first
// hop over our own transport, and RETURNS the collected ACK to the caller
// (runSourceCascade) instead of writing it to a sourceTp.
//
// This is the crux of source-driven cascade: the RSN builds the nested cascade
// with the source as the OUTERMOST layer (signed for the source's PK). The
// source must consume that layer itself — shipping it verbatim to the first hop
// made the hop reject it ("RSN signature verification failed"), since it was
// signed for the source's PK, not the hop's.
func (ch *CascadeHandler) ProcessLocalOrigin(payload []byte) (*routing.CascadeAck, error) {
	msg, err := routing.UnmarshalCascadeSetup(payload)
	if err != nil {
		return nil, fmt.Errorf("cascade origin: unmarshal: %w", err)
	}
	if _, ok := ch.trustedRSNs[msg.RSNPK]; !ok {
		return nil, routing.ErrCascadeUntrustedRSN
	}
	if err := msg.Verify(ch.localPK); err != nil {
		return nil, err
	}
	switch msg.Phase {
	case routing.CascadePhaseReserve:
		return ch.processReserve(msg)
	case routing.CascadePhaseInstall:
		return ch.processInstall(msg)
	default:
		return nil, fmt.Errorf("cascade origin: unknown phase %d", msg.Phase)
	}
}

func (ch *CascadeHandler) handleAck(p routing.Packet) {
	ack, err := routing.UnmarshalCascadeAck(p.Payload())
	if err != nil {
		ch.log.WithError(err).Warn("Cascade: failed to unmarshal ACK")
		return
	}

	ch.acks.dispatch(ack.SessionID, p)
}

// relayAndWait sends the cascade payload to the next hop transport and waits for an ACK.
func (ch *CascadeHandler) relayAndWait(relayTpID uuid.UUID, sessionID uint64, payload []byte) (*routing.CascadeAck, error) {
	// Find the relay transport.
	tp, err := ch.tm.GetTransportByID(relayTpID)
	if err != nil {
		return nil, fmt.Errorf("relay transport %s not found: %w", relayTpID, err)
	}

	// Build the packet.
	pkt, err := routing.MakeCascadeSetupPacket(payload)
	if err != nil {
		return nil, fmt.Errorf("make relay packet: %w", err)
	}

	// Register for ACK.
	waitCh := ch.acks.register(sessionID)

	// Send the relay.
	if err := tp.WriteRawPacket(pkt); err != nil {
		ch.acks.unregister(sessionID)
		return nil, fmt.Errorf("write relay packet: %w", err)
	}

	// Wait for ACK with timeout.
	select {
	case ackPkt := <-waitCh:
		return routing.UnmarshalCascadeAck(ackPkt.Payload())
	case <-time.After(ch.defaultTimeout):
		ch.acks.unregister(sessionID)
		return nil, fmt.Errorf("cascade ACK timeout (session %d)", sessionID)
	}
}

func (ch *CascadeHandler) sendAck(tp *transport.ManagedTransport, ack *routing.CascadeAck) {
	data, err := ack.Marshal()
	if err != nil {
		ch.log.WithError(err).Warn("Cascade: failed to marshal ACK")
		return
	}
	pkt, err := routing.MakeCascadeAckPacket(data)
	if err != nil {
		ch.log.WithError(err).Warn("Cascade: failed to make ACK packet")
		return
	}
	if err := tp.WriteRawPacket(pkt); err != nil {
		ch.log.WithError(err).Warn("Cascade: failed to send ACK")
	}
}

func (ch *CascadeHandler) sendErrorAck(tp *transport.ManagedTransport, sessionID uint64, phase uint8, errMsg string) {
	ack := &routing.CascadeAck{
		SessionID: sessionID,
		Phase:     phase,
		Error:     errMsg,
	}
	ch.sendAck(tp, ack)
}
