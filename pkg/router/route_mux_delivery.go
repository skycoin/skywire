// Package router pkg/router/route_mux_delivery.go c2-net-routing
package router

import (
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/routing"
)

// perFrameSealOverhead is the 16-byte AEAD tag appended to each frame (AES-GCM and
// ChaCha20-Poly1305).
const perFrameSealOverhead = 16

// frameOverhead is what a sequenced data frame spends on top of the application
// payload: the sequence number, plus the AEAD tag once per-frame noise is wired.
func (m *routeMux) frameOverhead() int {
	overhead := routing.SeqSize
	if m.seal != nil {
		overhead += perFrameSealOverhead
	}
	if m.deliveryCRC {
		overhead += routing.DeliveryCRCSize
	}
	return overhead
}

// wrapPayload builds a sequenced packet, stores it for retransmit tagged with the
// transport UUID (uuid.Nil if unknown), and returns it with its sequence.
func (m *routeMux) wrapPayload(routeID routing.RouteID, data []byte, tpID uuid.UUID) (routing.Packet, uint32, error) {
	// Reject oversized frames before taking a seq, or the hole stalls the peer forever. Write
	// already segments, so this is only a guard.
	if len(data)+m.frameOverhead() > math.MaxUint16 {
		return nil, 0, routing.ErrPayloadTooBig
	}
	if isMuxCtrlSeq(m.writeSeq.Load()) {
		return nil, 0, errDataSeqSpent
	}
	seq := m.writeSeq.Add(1) - 1
	// Stamp the CRC32C of (seq || payload) before sealing, so retransmits and FEC rebuilds
	// reproduce identical bytes (delivery_crc.go).
	if m.deliveryCRC {
		data = stampDeliveryCRC(seq, data)
	}
	// Seal under seq as nonce and store the sealed bytes, so a retransmit sends identical
	// ciphertext and the receiver opens frames out of order.
	if m.seal != nil {
		data = m.seal(seq, data)
	}
	packet, err := routing.MakeSequencedDataPacket(routeID, seq, data)
	if err != nil {
		return nil, 0, err
	}

	// Store for retransmission before sending
	if m.sackEnabled && m.retxBuf != nil {
		m.retxBuf.Store(seq, data, tpID) //nolint:errcheck
	}

	// Feed the sealed payload to the FEC striper. RouteGroup.write sends queued repair frames.
	m.fecOnSend(seq, data)

	// Stamp the TLP idle timer: new data just went out, so the tail-loss probe
	// clock restarts. A probe only fires once this stays quiet for a PTO.
	m.lastSendNano.Store(time.Now().UnixNano())

	return packet, seq, nil
}

// deliverData inserts a packet in the reorder buffer and returns payloads now in order.
// A nil leg skips payload and duplicate attribution.
func (m *routeMux) deliverData(leg *muxLeg, seq uint32, data []byte) (delivered [][]byte, gapDetected bool) {
	// Record the sealed payload for FEC before opening, since reconstruction reproduces it.
	m.fecOnRecvData(seq, data)

	// Open before reorder. A frame that fails (tamper, or stale seq after rekey) is dropped and
	// retransmitted if missing.
	if m.open != nil {
		pt, err := m.open(seq, data)
		if err != nil {
			// Count AEAD failures router-wide so `visor state --select mux` shows them for all groups.
			noteAEADFailure()
			if m.logger != nil {
				m.logger.WithError(err).Tracef("per-frame open failed for seq %d; dropping", seq)
			}
			return nil, false
		}
		data = pt
	}

	// Credit payload to the first arrival leg only, checked before RecordReceived, so per-leg
	// totals equal the transfer size.
	if leg != nil {
		created := true
		if m.reorderBuf != nil && seq < m.reorderBuf.NextSeq() {
			created = false // already delivered
		} else if m.sackTracker != nil && m.sackTracker.alreadyBuffered(seq) {
			created = false // already buffered out of order
		}
		if created {
			leg.recordPayload(uint64(len(data)))
		} else {
			leg.recordDup(uint64(len(data)))
		}
	}

	// Insert first and record only if buffered, or a dropped packet gets SACKed and never
	// resent. Delivered frames run contiguously from startSeq, which the CRC relies on.
	startSeq := m.reorderBuf.NextSeq()

	var dropped bool
	delivered, dropped = m.reorderBuf.InsertOrDrop(seq, data)
	if dropped {
		m.reorderDrops.Add(1)
		if m.logger != nil {
			m.logger.Debugf("reorder buffer full: dropped seq %d (not SACKed, sender will retransmit)", seq)
		}
	}

	if m.sackEnabled && m.sackTracker != nil {
		if dropped {
			// The frontier is gap-blocked and this arrival was discarded: still ask
			// for a SACK so the sender resends the sequence the frontier waits on.
			gapDetected = true
		} else {
			gapDetected = m.sackTracker.RecordReceived(seq)
		}
	}

	// Sync SACK tracker with reorder buffer delivery state
	if m.sackEnabled && m.sackTracker != nil {
		m.sackTracker.AdvanceContiguous(m.reorderBuf.NextSeq())
	}

	// If this frame completed a FEC quorum, rebuild the stuck frontier frames now and append
	// them in order.
	if m.fecEnabled {
		if extra := m.fecTryAdvance(); len(extra) > 0 {
			delivered = append(delivered, extra...)
		}
	}

	// Delivery check, LAST: everything above may still add to the in-order run,
	// and the point of this check is the bytes that actually reach the app.
	if m.deliveryCRC && len(delivered) > 0 {
		delivered = m.verifyDelivered(startSeq, delivered)
	}

	return delivered, gapDetected
}

// verifyDelivered checks and strips CRCs of a run starting at startSeq. A mismatch delivers
// nothing further and onDeliveryCorrupt closes the group.
func (m *routeMux) verifyDelivered(startSeq uint32, delivered [][]byte) [][]byte {
	if m.deliveryCorrupt.Load() {
		return nil
	}
	out := delivered[:0]
	for i, frame := range delivered {
		seq := startSeq + uint32(i)
		payload, ok := checkDeliveryCRC(seq, frame)
		if !ok {
			noteDeliveryCRCFailure()
			m.deliveryCorrupt.Store(true)
			if m.logger != nil {
				m.logger.Warnf("delivery CRC mismatch on group port %d at seq %d: closing the group", m.groupPort, seq)
			}
			if m.onDeliveryCorrupt != nil {
				m.onDeliveryCorrupt()
			}
			return out
		}
		out = append(out, payload)
	}
	return out
}

// gapAge exposes the reorder buffer's current frontier-gap age (0 if the stream
// is contiguous). Used by the route group's fast data-progress prune.
func (m *routeMux) gapAge() time.Duration {
	if m.reorderBuf == nil {
		return 0
	}
	return m.reorderBuf.GapAge()
}

// reorderPending returns how many packets are buffered out of order. A climbing value with
// an open gap means a stalled leg.
func (m *routeMux) reorderPending() int {
	if m.reorderBuf == nil {
		return 0
	}
	return m.reorderBuf.Pending()
}

// reorderNextSeq returns the sequence the reorder buffer waits on, the missing one when a
// gap is stuck.
func (m *routeMux) reorderNextSeq() uint32 {
	if m.reorderBuf == nil {
		return 0
	}
	return m.reorderBuf.NextSeq()
}

// writeSeqValue returns the count of DATA frames this mux has emitted (the next
// outgoing sequence number). A cheap aggregate outbound-progress counter.
func (m *routeMux) writeSeqValue() uint32 {
	return m.writeSeq.Load()
}
