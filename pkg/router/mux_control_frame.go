// Package router pkg/router/mux_control_frame.go c2-net-routing
//
// In-band re-home and split control in a DataPacket, which any relay forwards. It uses a
// reserved seq band outside reorder and SACK, sealed by the group at the peer.
package router

import (
	"context"
	"errors"
	"math"

	"github.com/skycoin/skywire/pkg/routing"
)

// muxCtrlSeqBase is the bottom of the control seq band. Frames at or above it never reach
// the reorder buffer, and its own counter keeps AEAD nonces unique.
const muxCtrlSeqBase uint32 = 0xFF000000

// errCtrlFrameIntegrity is a control frame failing its CRC32C. It is dropped and the ack
// timeout recovers.
var errCtrlFrameIntegrity = errors.New("leg control frame failed its integrity check")

// errDataSeqSpent tells the application to open a new stream. The peer would take
// any further frame for a control frame.
var errDataSeqSpent = errors.New("this route group has used up its sequence numbers")

// isMuxCtrlSeq reports whether a mux sequence number belongs to the reserved
// control band.
func isMuxCtrlSeq(seq uint32) bool { return seq >= muxCtrlSeqBase }

// nextCtrlSeq mints the next control-band sequence number. Its own counter, so
// a control frame neither consumes nor skips a data sequence.
func (m *routeMux) nextCtrlSeq() uint32 {
	n := m.ctrlSeq.Add(1) - 1
	return muxCtrlSeqBase + n%(math.MaxUint32-muxCtrlSeqBase)
}

// wrapControl builds a control frame with AEAD or CRC32C. It is never retransmit-buffered or
// FEC coded, since the ack timeout is the retry.
func (m *routeMux) wrapControl(routeID routing.RouteID, body []byte) (routing.Packet, error) {
	seq := m.nextCtrlSeq()
	if m.seal != nil {
		body = m.seal(seq, body)
	} else {
		body = stampDeliveryCRC(seq, body)
	}
	return routing.MakeSequencedDataPacket(routeID, seq, body)
}

// unwrapControl reverses wrapControl, returning the control body.
func (m *routeMux) unwrapControl(seq uint32, frame []byte) ([]byte, error) {
	if m.open != nil {
		return m.open(seq, frame)
	}
	body, ok := checkDeliveryCRC(seq, frame)
	if !ok {
		return nil, errCtrlFrameIntegrity
	}
	return body, nil
}

// legControlDialect is how one leg control message is carried on the wire. The
// zero value is the in-band frame: it is what every send uses now.
type legControlDialect uint8

const (
	// legControlInBand carries the message as a mux control frame inside a
	// DataPacket — forwarded by every relay, whatever it runs.
	legControlInBand legControlDialect = iota
	// legControlLegacy is the raw LegRehomePacket, kept only to receive from older peers and
	// answer them in kind.
	legControlLegacy
)

// isMuxControlPacket reports an in-band control frame. Check it first, so such a frame never
// marks the peer as old or enters the reorder buffer.
func (rg *RouteGroup) isMuxControlPacket(packet routing.Packet) bool {
	return rg.mux != nil && len(packet.Payload()) >= routing.SeqSize &&
		isMuxCtrlSeq(packet.SequenceNumber())
}

// handleMuxControlFrame opens the frame and feeds the re-home/split state machine. It never
// errors, and an unreadable frame is dropped.
func (rg *RouteGroup) handleMuxControlFrame(packet routing.Packet) error {
	body, err := rg.mux.unwrapControl(packet.SequenceNumber(), packet.DataPayloadAfterSeq())
	if err != nil {
		noteAEADFailure()
		rg.logger.WithError(err).Debug("Leg control: dropping a frame that failed its integrity check")
		return nil
	}
	if tpID, ok := routing.DecodeLegGoneFrame(body); ok {
		rg.handleLegGone(tpID)
		return nil
	}
	kind, nonce, srcPort, dstPort, flags, ok := routing.DecodeLegControlFrame(body)
	if !ok || kind != routing.LegControlKindRehome {
		rg.logger.Debug("Leg control: dropping a malformed or unknown in-band frame")
		return nil
	}
	globalMuxCounters.legControlsInBand.Add(1)
	rg.dispatchLegControl(packet.RouteID(), nonce, srcPort, dstPort, flags, legControlInBand)
	return nil
}

// legControlPacket builds one leg control message in the given dialect.
func (rg *RouteGroup) legControlPacket(id routing.RouteID, nonce uint64, srcPort, dstPort routing.Port,
	flags byte, dialect legControlDialect) (routing.Packet, error) {
	if dialect == legControlInBand && rg.mux != nil && rg.mux.legRehomeEnabled {
		body := routing.EncodeLegControlFrame(routing.LegControlKindRehome, nonce, srcPort, dstPort, flags)
		return rg.mux.wrapControl(id, body)
	}
	// Legacy only, answering a peer that used it or a group with no mux.
	return routing.MakeLegRehomePacket(id, nonce, srcPort, dstPort, flags), nil
}

// writeLegControl sends a control message over leg's chain. This group seals it, so it must
// be the group owning the chain at the peer on arrival.
func (rg *RouteGroup) writeLegControl(leg *rehomeLeg, nonce uint64, srcPort, dstPort routing.Port,
	flags byte, dialect legControlDialect) error {
	if leg == nil || leg.fwd == nil || leg.tp == nil {
		return errors.New("no chain to send the leg control message on")
	}
	pkt, err := rg.legControlPacket(leg.fwd.NextRouteID(), nonce, srcPort, dstPort, flags, dialect)
	if err != nil {
		return err
	}
	if dialect == legControlInBand {
		globalMuxCounters.legControlsInBandSent.Add(1)
	}
	return rg.writePacket(context.Background(), leg.tp, pkt, leg.fwd.KeyRouteID())
}

// firstLeg names this group's first chain, for a reply that must ride a chain
// the group has just taken over.
func (rg *RouteGroup) firstLeg() *rehomeLeg {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	if len(rg.legs) == 0 || rg.legs[0].fwd == nil {
		return nil
	}
	return &rehomeLeg{fwd: rg.legs[0].fwd, tp: rg.legs[0].tp}
}
