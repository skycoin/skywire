// Package router pkg/router/route_mux_ack.go c2-net-routing
package router

import (
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// sackMinIntervalDefault is the minimum gap between SACKs, well under retxMinAge so a real
// loss is signaled several times while reorder floods collapse.
const sackMinIntervalDefault = 25 * time.Millisecond

// shouldSendSACK reports whether the SACK interval has passed. Concurrency-safe, since only
// the CAS winner returns true.
func (m *routeMux) shouldSendSACK() bool {
	now := time.Now().UnixNano()
	prev := m.lastSACKNano.Load()
	if now-prev < int64(m.knDur(routersettings.SackMinInterval)) {
		return false
	}
	return m.lastSACKNano.CompareAndSwap(prev, now)
}

// shouldSendHolSACK allows one proactive HoL SACK per interval (about a fast-leg RTT), on
// its own clock. Only the CAS winner returns true.
func (m *routeMux) shouldSendHolSACK(interval time.Duration) bool {
	now := time.Now().UnixNano()
	prev := m.holSACKNano.Load()
	if now-prev < int64(interval) {
		return false
	}
	return m.holSACKNano.CompareAndSwap(prev, now)
}

// generateSACK returns the current SACK state for sending to the peer:
// the last contiguous sequence plus a full-window received bitmap.
func (m *routeMux) generateSACK() (lastContig uint32, words []uint64) {
	if !m.sackEnabled || m.sackTracker == nil {
		return 0, nil
	}
	return m.sackTracker.GenerateSACK()
}

// processSACK returns sequences needing retransmission, for callers without DSACK side
// effects. The live path uses onSACKReceived (rack_tlp.go).
func (m *routeMux) processSACK(lastContig uint32, words []uint64) []uint32 {
	if !m.sackEnabled || m.retxBuf == nil {
		return nil
	}
	return m.retxBuf.ProcessSACK(lastContig, words, m.rackThreshold())
}

// takeDSACK returns a pending duplicate sequence once, for the next SACK. It returns
// (0, false) if SACK is off or none is pending.
func (m *routeMux) takeDSACK() (uint32, bool) {
	if !m.sackEnabled || m.sackTracker == nil {
		return 0, false
	}
	return m.sackTracker.takeDSACK()
}

// rackThreshold is the loss threshold, the slowest active leg RTT times the reorder factor,
// floored and capped, with a default until RTTs are known (RFC 8985).
func (m *routeMux) rackThreshold() time.Duration {
	maxRtt := m.maxActiveLegRTTms()
	if maxRtt <= 0 {
		return m.knDur(routersettings.RackDefaultNoRTT)
	}
	// Use the larger of ping RTT and send-to-ack delay, since a saturated leg's queue delays
	// acks by seconds and presuming loss within that is spurious.
	if ad := m.ackDelayMs(); ad > maxRtt {
		maxRtt = ad
	}
	th := time.Duration(maxRtt*m.rackFactor()) * time.Millisecond
	if th < m.knDur(routersettings.RackFloor) {
		th = m.knDur(routersettings.RackFloor)
	}
	// The ceiling never undercuts one measured RTT, or bufferbloat past rackCeil makes every
	// in-flight packet look lost and causes a retransmit storm.
	ceil := m.knDur(routersettings.RackCeil)
	if rttDur := time.Duration(maxRtt) * time.Millisecond; rttDur > ceil {
		ceil = rttDur
	}
	if th > ceil {
		th = ceil
	}
	return th
}

// recordAckDelay folds a sample into the EWMA, rising fast (a=0.5) to track a queue and
// decaying slowly (a=0.125) so one fast ack does not re-arm eager retransmit.
func (m *routeMux) recordAckDelay(d time.Duration) {
	ms := float64(d) / float64(time.Millisecond)
	for {
		cur := m.ackDelayMilli.Load()
		curMs := float64(cur) / 1000
		alpha := 0.125
		if ms > curMs {
			alpha = 0.5
		}
		next := int64((curMs + alpha*(ms-curMs)) * 1000)
		if m.ackDelayMilli.CompareAndSwap(cur, next) {
			return
		}
	}
}

// ackDelayMs returns the EWMA send→ack delay in milliseconds (0 = no sample).
func (m *routeMux) ackDelayMs() float64 {
	return float64(m.ackDelayMilli.Load()) / 1000
}

// ackDelayEst is one leg's send-to-ack EWMA and last sample time. lastNano expires it with
// the transfer, so one transfer's queue does not carry into the next.
type ackDelayEst struct {
	ms       float64
	lastNano int64
}

// ackDelayStale is how long a leg's estimate survives without a sample. Past it the
// first-hop latency is the basis again.
const ackDelayStale = 5 * time.Second

// recordAckDelayTp folds one send→ack delay sample into the leg's own EWMA
// (same asymmetric α as recordAckDelay: fast up, slow down).
func (m *routeMux) recordAckDelayTp(tpID uuid.UUID, d time.Duration) {
	ms := float64(d) / float64(time.Millisecond)
	now := time.Now().UnixNano()
	m.ackDelayByTpMu.Lock()
	if m.ackDelayByTp == nil {
		m.ackDelayByTp = make(map[uuid.UUID]*ackDelayEst)
	}
	cur := m.ackDelayByTp[tpID]
	if cur == nil {
		cur = new(ackDelayEst)
		m.ackDelayByTp[tpID] = cur
	}
	if cur.ms == 0 || now-cur.lastNano > int64(ackDelayStale) {
		// Seed with the whole first sample, or one after an idle gap. An EWMA from zero halves it.
		cur.ms = ms
	} else {
		alpha := 0.125
		if ms > cur.ms {
			alpha = 0.5
		}
		cur.ms += alpha * (ms - cur.ms)
	}
	cur.lastNano = now
	// Fold one sample per leg per SBDSampleInterval into bottleneck detection (bottleneck.go).
	// Decide under this lock, call the hook after unlocking since it takes legLivenessMu.
	fold := false
	if m.onLegDelaySample != nil {
		if iv := int64(SBDSampleInterval()); now-m.sbdFoldNano[tpID] >= iv {
			if m.sbdFoldNano == nil {
				m.sbdFoldNano = make(map[uuid.UUID]int64)
			}
			m.sbdFoldNano[tpID] = now
			fold = true
		}
	}
	m.ackDelayByTpMu.Unlock()
	if fold {
		m.onLegDelaySample(tpID, ms)
	}
}

// setLegE2ERTT records one leg's smoothed end-to-end round-trip latency (ms),
// as measured by the leg-liveness pong. Non-positive values are ignored.
func (m *routeMux) setLegE2ERTT(tpID uuid.UUID, ms float64) {
	if ms <= 0 || tpID == uuid.Nil {
		return
	}
	m.legE2EMu.Lock()
	if m.legE2EByTp == nil {
		m.legE2EByTp = make(map[uuid.UUID]float64)
	}
	m.legE2EByTp[tpID] = ms
	m.legE2EMu.Unlock()
}

// legE2ERttMsTp returns the leg's smoothed end-to-end RTT in ms, 0 if no pong. It does not
// expire, since pongs keep measuring idle legs.
func (m *routeMux) legE2ERttMsTp(tpID uuid.UUID) float64 {
	m.legE2EMu.RLock()
	defer m.legE2EMu.RUnlock()
	return m.legE2EByTp[tpID]
}

// legDelayBasisMs returns the larger of the send-to-ack delay and end-to-end RTT, 0 if
// neither, since each alone can under-report and declare in-flight frames lost.
func (m *routeMux) legDelayBasisMs(tpID uuid.UUID) float64 {
	basis := m.ackDelayMsTp(tpID)
	if e2e := m.legE2ERttMsTp(tpID); e2e > basis {
		basis = e2e
	}
	return basis
}

// ackDelayMsTp returns the leg's EWMA send→ack delay in milliseconds (0 = no
// sample yet for that transport, or none for ackDelayStale).
func (m *routeMux) ackDelayMsTp(tpID uuid.UUID) float64 {
	now := time.Now().UnixNano()
	m.ackDelayByTpMu.Lock()
	defer m.ackDelayByTpMu.Unlock()
	e := m.ackDelayByTp[tpID]
	if e == nil || now-e.lastNano > int64(ackDelayStale) {
		return 0
	}
	return e.ms
}

// rackThresholdFor is rackThreshold for one leg, waiting on the leg's own delay if larger.
// It is never below the group-wide threshold.
func (m *routeMux) rackThresholdFor(tpID uuid.UUID) time.Duration {
	return m.rackThresholdForWith(m.rackThreshold(), tpID)
}

// rackThresholdForWith takes the group threshold precomputed and takes no leg-table lock,
// so the SACK handler can call it under the retx lock without deadlock.
func (m *routeMux) rackThresholdForWith(th time.Duration, tpID uuid.UUID) time.Duration {
	// Use max(send-to-ack delay, end-to-end RTT). The first alone is often empty, which left
	// slow legs judged on the fast leg's clock.
	ad := m.legDelayBasisMs(tpID)
	if ad <= 0 {
		return th
	}
	own := time.Duration(ad*m.rackFactor()) * time.Millisecond
	// Never clamp the wait below the leg's basis times the margin, or a queue-deep leg
	// retransmits frames still in ordinary flight. The basis already bounds it.
	if own < th {
		return th
	}
	return own
}

// maxActiveLegRTTms returns the slowest active leg's EWMA ecfRttMs in ms (0 if none), the
// basis for RACK and TLP. It is end to end, since first-hop RTT retransmits everything.
func (m *routeMux) maxActiveLegRTTms() float64 {
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	maxRtt := 0.0
	for _, lc := range m.legs {
		if lc == nil {
			continue
		}
		if lc.standby {
			continue // active legs only
		}
		if lc.ecfRttMs > maxRtt {
			maxRtt = lc.ecfRttMs
		}
	}
	return maxRtt
}

// getRetxPayload retrieves a stored payload for retransmission.
func (m *routeMux) getRetxPayload(seq uint32) []byte {
	if m.retxBuf == nil {
		return nil
	}
	return m.retxBuf.Get(seq)
}

// heldRetxSeqs returns every unacked sequence in the retx buffer, ascending, nil without
// SACK. Used by the demote-time flush.
func (m *routeMux) heldRetxSeqs() []uint32 {
	if !m.sackEnabled || m.retxBuf == nil {
		return nil
	}
	return m.retxBuf.Seqs()
}

// heldRetxSeqsOnTps returns held sequences last sent on the transports (plus unknown ones),
// ascending. Keyed by UUID because leg indices shift.
func (m *routeMux) heldRetxSeqsOnTps(tpIDs []uuid.UUID) []uint32 {
	if !m.sackEnabled || m.retxBuf == nil || len(tpIDs) == 0 {
		return nil
	}
	set := make(map[uuid.UUID]bool, len(tpIDs))
	for _, id := range tpIDs {
		if id != uuid.Nil {
			set[id] = true
		}
	}
	return m.retxBuf.HeldSeqsOnTps(set)
}

// retxSetTp re-tags a held sequence's last-send transport after a retransmit
// moved it to a different leg, keeping the demote-flush attribution honest.
func (m *routeMux) retxSetTp(seq uint32, tpID uuid.UUID) {
	if m.retxBuf == nil {
		return
	}
	m.retxBuf.SetTpID(seq, tpID)
}

// forgetLeg drops the per-transport delay and latency estimates of a leg that
// has left the group.
func (m *routeMux) forgetLeg(tpID uuid.UUID) {
	m.ackDelayByTpMu.Lock()
	delete(m.ackDelayByTp, tpID)
	delete(m.sbdFoldNano, tpID)
	m.ackDelayByTpMu.Unlock()
	m.legE2EMu.Lock()
	delete(m.legE2EByTp, tpID)
	m.legE2EMu.Unlock()
}
