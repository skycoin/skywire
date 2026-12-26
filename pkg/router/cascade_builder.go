// Package router pkg/router/cascade_builder.go c2-net-routing
//
// CascadeBuilder builds nested cascade messages from last hop to first, each layer signed
// for its target visor.
package router

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// CascadeBuilder builds cascade messages. The RSN-side one signs and never sends. The
// source-side one holds no key and only injects pre-signed bytes and collects ACKs.
type CascadeBuilder struct {
	log   *logging.Logger
	rsnPK cipher.PubKey
	rsnSK cipher.SecKey
	tm    *transport.Manager

	// acks maps sessionIDs to waiting senders. On the source it is shared with the
	// CascadeHandler, which receives the ACKs.
	acks *ackRegistry

	sessionCounter uint64
	sessionMu      sync.Mutex

	reserveTimeout time.Duration
	installTimeout time.Duration
}

// NewCascadeBuilder creates a signing builder for the RSN.
func NewCascadeBuilder(
	log *logging.Logger,
	rsnPK cipher.PubKey,
	rsnSK cipher.SecKey,
	tm *transport.Manager,
) *CascadeBuilder {
	return &CascadeBuilder{
		log:            log,
		rsnPK:          rsnPK,
		rsnSK:          rsnSK,
		tm:             tm,
		acks:           newAckRegistry(),
		reserveTimeout: 6 * time.Second,
		installTimeout: 10 * time.Second,
	}
}

// NewSourceCascadeBuilder creates a send-only builder for the source visor, with no RSN key,
// sharing the ack registry with its CascadeHandler.
func NewSourceCascadeBuilder(
	log *logging.Logger,
	tm *transport.Manager,
	acks *ackRegistry,
) *CascadeBuilder {
	if acks == nil {
		acks = newAckRegistry()
	}
	return &CascadeBuilder{
		log:  log,
		tm:   tm,
		acks: acks,
		// A relay tells the sessions of different setup nodes apart by this number.
		sessionCounter: rand.Uint64(), //nolint:gosec
		reserveTimeout: 6 * time.Second,
		installTimeout: 10 * time.Second,
	}
}

// SetTimeouts configures per-phase timeouts.
func (cb *CascadeBuilder) SetTimeouts(reserve, install time.Duration) {
	cb.reserveTimeout = reserve
	cb.installTimeout = install
}

func (cb *CascadeBuilder) nextSessionID() uint64 {
	cb.sessionMu.Lock()
	defer cb.sessionMu.Unlock()
	cb.sessionCounter++
	return cb.sessionCounter
}

// BuildReserveMessage builds a nested reserve cascade. Targets are hops[0].From, each
// intermediary and the destination.
func (cb *CascadeBuilder) BuildReserveMessage(hops []routing.Hop, reserveN uint8) (uint64, []byte, error) {
	if len(hops) == 0 {
		return 0, nil, fmt.Errorf("cascade: no hops")
	}

	sessionID := cb.nextSessionID()
	var nonce uint64

	// Build targets list: [A, C, D, ..., B] (source + intermediaries + destination)
	type hopTarget struct {
		pk        cipher.PubKey
		relayTpID uuid.UUID // transport to relay Payload on (zero for terminal)
	}
	targets := make([]hopTarget, 0, len(hops)+1)
	targets = append(targets, hopTarget{pk: hops[0].From, relayTpID: hops[0].TpID})
	for i := range hops {
		var relayID uuid.UUID
		if i < len(hops)-1 {
			relayID = hops[i+1].TpID
		}
		targets = append(targets, hopTarget{pk: hops[i].To, relayTpID: relayID})
	}

	// Build nested from last to first.
	var innerPayload []byte
	for i, target := range slices.Backward(targets) {
		nonce++
		msg := &routing.CascadeSetup{
			Phase:     routing.CascadePhaseReserve,
			SessionID: sessionID,
			RSNPK:     cb.rsnPK,
			Nonce:     nonce,
			ReserveN:  reserveN,
			RelayTpID: target.relayTpID,
			Payload:   innerPayload,
		}
		if err := msg.Sign(target.pk, cb.rsnSK); err != nil {
			return 0, nil, fmt.Errorf("cascade sign hop %d: %w", i, err)
		}
		data, err := msg.Marshal()
		if err != nil {
			return 0, nil, fmt.Errorf("cascade marshal hop %d: %w", i, err)
		}
		innerPayload = data
	}

	return sessionID, innerPayload, nil
}

// BuildInstallMessage builds a nested install cascade. A non-zero edgeDesc marks the terminal
// hop to create a route group, so pass zero when it must not.
func (cb *CascadeBuilder) BuildInstallMessage(
	hops []routing.Hop,
	sessionID uint64,
	rulesPerHop map[cipher.PubKey][]routing.Rule,
	edgeDesc routing.RouteDescriptor,
) ([]byte, error) {
	if len(hops) == 0 {
		return nil, fmt.Errorf("cascade: no hops")
	}

	var nonce uint64

	// Same target list as BuildReserveMessage.
	type hopTarget struct {
		pk        cipher.PubKey
		relayTpID uuid.UUID
	}
	targets := make([]hopTarget, 0, len(hops)+1)
	targets = append(targets, hopTarget{pk: hops[0].From, relayTpID: hops[0].TpID})
	for i := range hops {
		var relayID uuid.UUID
		if i < len(hops)-1 {
			relayID = hops[i+1].TpID
		}
		targets = append(targets, hopTarget{pk: hops[i].To, relayTpID: relayID})
	}

	// Build nested from last to first.
	var innerPayload []byte
	for i, target := range slices.Backward(targets) {
		nonce++
		rules := rulesPerHop[target.pk]
		ruleData := routing.SerializeRules(rules)

		msg := &routing.CascadeSetup{
			Phase:     routing.CascadePhaseInstall,
			SessionID: sessionID,
			RSNPK:     cb.rsnPK,
			Nonce:     nonce,
			RuleData:  ruleData,
			RelayTpID: target.relayTpID,
			Payload:   innerPayload,
		}
		// Mark the terminal hop (the responding destination) as a route-group
		// edge so it calls IntroduceRules. Signed below along with the rest.
		if i == len(targets)-1 {
			msg.EdgeDesc = edgeDesc
		}
		if err := msg.Sign(target.pk, cb.rsnSK); err != nil {
			return nil, fmt.Errorf("cascade sign hop %d: %w", i, err)
		}
		data, err := msg.Marshal()
		if err != nil {
			return nil, fmt.Errorf("cascade marshal hop %d: %w", i, err)
		}
		innerPayload = data
	}

	return innerPayload, nil
}

// SendCascade sends a cascade payload to the first hop and waits for the ACK.
// firstHopTpID is the transport connecting the RSN to the first hop.
func (cb *CascadeBuilder) SendCascade(ctx context.Context, firstHopTpID uuid.UUID, sessionID uint64, payload []byte, timeout time.Duration) (*routing.CascadeAck, error) {
	tp, err := cb.tm.GetTransportByID(firstHopTpID)
	if err != nil {
		return nil, fmt.Errorf("cascade: first hop transport %s not found: %w", firstHopTpID, err)
	}

	pkt, err := routing.MakeCascadeSetupPacket(payload)
	if err != nil {
		return nil, fmt.Errorf("cascade: make packet: %w", err)
	}

	// Register for ACK.
	waitCh := cb.acks.register(sessionID)

	if err := tp.WriteRawPacket(pkt); err != nil {
		cb.acks.unregister(sessionID)
		return nil, fmt.Errorf("cascade: write to first hop: %w", err)
	}

	select {
	case ackPkt := <-waitCh:
		return routing.UnmarshalCascadeAck(ackPkt.Payload())
	case <-ctx.Done():
		cb.acks.unregister(sessionID)
		return nil, ctx.Err()
	case <-time.After(timeout):
		cb.acks.unregister(sessionID)
		return nil, fmt.Errorf("cascade: ACK timeout (session %d)", sessionID)
	}
}

// HandleAck is called by the transport manager's cascade handler when an
// ACK arrives on one of the RSN's transports. Dispatches to the waiting sender.
func (cb *CascadeBuilder) HandleAck(p routing.Packet, _ *transport.ManagedTransport) {
	if p.Type() != routing.CascadeAckPacket {
		return
	}
	ack, err := routing.UnmarshalCascadeAck(p.Payload())
	if err != nil {
		return
	}
	cb.acks.dispatch(ack.SessionID, p)
}

// AckRegistry returns the ack registry, for the visor's CascadeHandler to share.
func (cb *CascadeBuilder) AckRegistry() *ackRegistry {
	return cb.acks
}
