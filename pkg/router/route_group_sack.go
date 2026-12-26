// Package router pkg/router/route_group_sack.go c2-net-routing
package router

import (
	"context"
	"time"

	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// sendSACK sends a SACK packet with the current receiver state.
func (rg *RouteGroup) sendSACK() error {
	if rg.mux == nil || !rg.mux.sackEnabled {
		return nil
	}

	rg.mu.Lock()
	if len(rg.legs) == 0 || rg.legs[0].fwd == nil {
		rg.mu.Unlock()
		return nil
	}
	// The primary leg carries the SACK (control channel) unless it has gone
	// silent inbound while another leg has not — see routeMux.sackLeg.
	i := rg.mux.sackLeg(routersettings.SackLegSilence.Duration(), time.Now().UnixNano())
	if i >= len(rg.legs) || rg.legs[i].tp == nil || rg.legs[i].fwd == nil {
		i = 0
	}
	tp := rg.legs[i].tp
	rule := rg.legs[i].fwd
	rg.mu.Unlock()

	if tp == nil {
		return nil
	}

	if !rg.mux.sackTracker.Ready() {
		return nil
	}
	lastContig, words := rg.mux.generateSACK()
	// Attach a DSACK if a duplicate sequence arrived, so the sender widens its RACK window.
	// Peers without the field just read the bitmap.
	var packet routing.Packet
	if dsackSeq, ok := rg.mux.takeDSACK(); ok {
		packet = routing.MakeSACKPacketWithDSACK(rule.NextRouteID(), lastContig, words, dsackSeq)
	} else {
		packet = routing.MakeSACKPacket(rule.NextRouteID(), lastContig, words)
	}
	err := rg.writePacket(context.Background(), tp, packet, rule.KeyRouteID())
	if err != nil {
		rg.mux.sackSendErrors.Add(1)
		return err
	}
	// Count sent SACKs. If this climbs while the peer's retx_sent is flat, our SACKs are not
	// reaching it or it has nothing left to resend.
	rg.mux.sacksSent.Add(1)
	rg.mux.lastSACKSentNano.Store(time.Now().UnixNano())
	return nil
}

// handleSACKPacket processes a received SACK and retransmits missing packets.
func (rg *RouteGroup) handleSACKPacket(packet routing.Packet) error {
	if rg.mux == nil || !rg.mux.sackEnabled {
		return nil
	}

	lastContig := packet.SACKLastContiguousSeq()
	words := packet.SACKWords()
	dsackSeq, dsack := packet.SACKDSACK()

	// Count received SACKs before any retransmit decision, to diagnose wedges even when there
	// is nothing to resend.
	rg.mux.sacksRecv.Add(1)
	rg.mux.lastSACKRecvNano.Store(time.Now().UnixNano())

	// Reactive retransmit of holes past the RACK threshold. It also resets the TLP probe budget
	// and adapts the reorder factor from DSACK.
	retxSeqs := rg.mux.onSACKReceived(lastContig, words, dsackSeq, dsack)
	rg.mux.retxReqSACK.Add(uint64(len(retxSeqs)))

	// CapHOLRetx resends the frontier holes now on the fastest leg, one per fast-leg RTT, and
	// merges them with retxSeqs so none is sent twice. Nil if not negotiated.
	if rg.mux.holRetxEnabled {
		rg.mu.Lock()
		fastMs := rg.mux.fastestLegLatency(rg.legs)
		legRTT := rg.mux.legLatencyByTp(rg.legs)
		rg.mu.Unlock()
		if due := rg.mux.proactiveRetxSeqs(lastContig, words, fastMs, legRTT, time.Now()); len(due) > 0 {
			rg.mux.retxReqHOL.Add(uint64(len(due)))
			retxSeqs = mergeSeqs(retxSeqs, due)
		}
	}

	if len(retxSeqs) == 0 {
		return nil
	}

	rg.logger.Debugf("SACK: retransmitting %d packets", len(retxSeqs))

	return rg.resendSeqs(retxSeqs)
}

// mergeSeqs returns the de-duplicated union of two seq lists, so one SACK resends each seq
// once. Order does not matter.
func mergeSeqs(a, b []uint32) []uint32 {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	seen := make(map[uint32]struct{}, len(a)+len(b))
	out := make([]uint32, 0, len(a)+len(b))
	for _, s := range a {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, s := range b {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

// resendSeqs resends held sequences on the fastest non-standby leg, skipping purged ones.
// It returns the transport selection error when no leg is available.
func (rg *RouteGroup) resendSeqs(seqs []uint32) error {
	for _, seq := range seqs {
		data := rg.mux.getRetxPayload(seq)
		if data == nil {
			// The sequence is no longer buffered, so the gap cannot be filled. Count it
			// (retx_skipped_missing) to tell this wedge from one where SACKs never arrive.
			rg.mux.retxSkippedMissing.Add(1)
			continue
		}

		// Pick a ready leg this sequence has not tried. Avoiding only the last one let two dead
		// legs take turns while a live one sat unused.
		tried := rg.mux.retxBuf.TriedTps(seq)

		rg.mu.Lock()
		tp, rule, leg, untried, err := rg.nextRetxTransportUntried(tried)
		rg.mu.Unlock()
		if !untried {
			rg.mux.retxBuf.RetxCycleRestart(seq)
		}
		if err != nil {
			rg.mux.retxSendErrors.Add(1)
			return err
		}

		retxPacket, err := routing.MakeSequencedDataPacket(rule.NextRouteID(), seq, data)
		if err != nil {
			rg.mux.retxSendErrors.Add(1)
			return err
		}

		if err := rg.writePacket(context.Background(), tp, retxPacket, rule.KeyRouteID()); err != nil {
			rg.mux.retxSendErrors.Add(1)
			rg.logger.WithError(err).Warnf("failed to retransmit seq %d", seq)
		} else {
			// Count the retransmit against the leg that carried it, which may
			// not be the leg the sequence first went out on.
			leg.recordSent(uint64(retxPacket.Size()))
			leg.recordRetransmit() // separate loss signal for leg health
			// Re-tag the sequence's last-send transport so a later demote
			// flush attributes it to where it now rides, not where it started.
			if tp != nil {
				rg.mux.retxSetTp(seq, tp.Entry.ID)
			}
			// A frame just went out (incl. a TLP probe) — restart the TLP idle
			// timer so the next probe waits a fresh PTO rather than back-to-back.
			rg.mux.lastSendNano.Store(time.Now().UnixNano())
		}
	}
	return nil
}

// scheduleDelayedAck arms a one-shot ack timer, a no-op while one is pending. On firing it
// rechecks the SACK rate limit, so a gap SACK sent meanwhile suppresses it.
func (rg *RouteGroup) scheduleDelayedAck() {
	if !rg.delayedAckArmed.CompareAndSwap(0, 1) {
		return
	}
	time.AfterFunc(rg.knDur(routersettings.SackDelayedAckDelay), func() {
		rg.delayedAckArmed.Store(0)
		if rg.isClosed() {
			return
		}
		if rg.mux != nil && rg.mux.shouldSendSACK() {
			_ = rg.sendSACK() //nolint:errcheck
		}
	})
}

// delayedAckDelayDefault is the delay before the one-shot ack. Long enough to coalesce a
// burst, short against TLP's PTO and the RACK threshold.
const delayedAckDelayDefault = 100 * time.Millisecond
