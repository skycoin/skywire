// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package sctp

import "time"

const (
	// A stale base RTT only makes the sender careful, so it is kept for long. A short window
	// would take the queue of a competing sender for the base.
	lossToleranceBaseRTTWindow = 5 * time.Minute
	// So many RTT samples of an unfinished round trip show a queue.
	lossToleranceMinSamples = 8
	// Loss is rated over at least this many chunks. One lost chunk of ten says nothing.
	lossToleranceMinChunks = 100
	// More than one lost chunk in this many is congestion, even without a delay.
	lossToleranceMaxLoss = 20
	// The window grows by this part of itself per round trip while nothing queues.
	lossToleranceGrowth = 8
)

// lossTolerance tells random loss from congestion. A full queue shows in the RTT, and a policer
// that drops without a queue shows in the share of lost chunks.
type lossTolerance struct {
	enabled bool

	baseRTT      *windowedMin
	roundStart   time.Time
	roundRTT     time.Duration // lowest RTT of the current round trip
	roundSamples int
	lastRTT      time.Duration // lowest RTT of the previous round trip

	// chunks sent after the last reduction of the window
	reducedAt       time.Time
	delivered, lost int
	rateLoss        bool // a round trip ended, so the counts may be rated

	// newest send time of a delivered chunk that was sent only once
	deliveredSendTime time.Time
}

func newLossTolerance(enabled bool) lossTolerance {
	return lossTolerance{enabled: enabled, baseRTT: newWindowedMin(lossToleranceBaseRTTWindow)}
}

// onDelivered records a chunk that is acknowledged for the first time.
func (l *lossTolerance) onDelivered(chunk *chunkPayloadData, now time.Time) {
	if !l.enabled {
		return
	}
	if chunk.since.After(l.reducedAt) {
		l.delivered++
	}
	if chunk.nSent != 1 {
		return // which of the transmissions arrived is not known
	}
	if chunk.since.After(l.deliveredSendTime) {
		l.deliveredSendTime = chunk.since
	}
	if rtt := now.Sub(chunk.since); l.roundSamples == 0 || rtt < l.roundRTT {
		l.roundRTT = rtt
	}
	l.roundSamples++
	if chunk.since.After(l.roundStart) {
		l.baseRTT.Push(now, l.roundRTT)
		l.lastRTT, l.roundSamples, l.roundStart, l.rateLoss = l.roundRTT, 0, now, true
	}
}

// onLost records a chunk right before it is sent again.
func (l *lossTolerance) onLost(c *chunkPayloadData) {
	if l.enabled && c.since.After(l.reducedAt) {
		l.lost++
	}
}

// onReduced starts a new count, as chunks sent before belong to the same congestion event.
func (l *lossTolerance) onReduced(now time.Time) {
	l.reducedAt, l.delivered, l.lost = now, 0, 0
}

// queueing reports whether packets wait in the path, or whether that is not known yet.
func (l *lossTolerance) queueing(now time.Time) bool {
	base := l.baseRTT.Min(now)
	limit := base + max(base/2, 20*time.Millisecond)

	return base <= 0 || l.lastRTT > limit ||
		(l.roundSamples >= lossToleranceMinSamples && l.roundRTT > limit)
}

// heavyLoss reports, at most once per round trip, whether too many chunks were lost.
func (l *lossTolerance) heavyLoss() bool {
	if !l.rateLoss || l.delivered+l.lost < lossToleranceMinChunks {
		return false
	}
	heavy := l.lost*lossToleranceMaxLoss > l.delivered+l.lost
	l.delivered, l.lost, l.rateLoss = 0, 0, false

	return heavy
}

// toleratesLoss reports whether a lost chunk is no reason to shrink the window.
// The caller should hold the lock.
func (a *Association) toleratesLoss() bool {
	return a.lossTolerance.enabled && !a.lossTolerance.queueing(time.Now())
}

// reduceCWND applies the formula of RFC 9260 section 7.2.3 for lost chunks.
// The caller should hold the lock.
func (a *Association) reduceCWND() {
	a.ssthresh = max32(a.CWND()/2, 4*a.MTU())
	a.setCWND(a.ssthresh)
	a.partialBytesAcked = 0
	a.lossTolerance.onReduced(time.Now())
}

// usesCWND reports whether the window holds back the sender. A window that is larger than what
// is in flight must not grow. The caller should hold the lock.
func (a *Association) usesCWND(totalBytesAcked int) bool {
	inFlight := a.inflightQueue.getNumBytes() + totalBytesAcked

	return !a.lossTolerance.enabled || uint64(inFlight) >= uint64(a.CWND())*3/4 //nolint:gosec // G115
}

// congestionAvoidanceStep returns how much the window grows per round trip.
// The caller should hold the lock.
func (a *Association) congestionAvoidanceStep() uint32 {
	step := max(a.MTU(), a.cwndCAStep)
	if !a.toleratesLoss() {
		return step
	}

	return max(step, a.CWND()/lossToleranceGrowth)
}

// lostRetransmission reports whether a chunk that was sent again is lost again, which otherwise
// waits for the T3 timer. A chunk sent later, and only once, was delivered before it.
// The caller should hold the lock.
func (a *Association) lostRetransmission(c *chunkPayloadData) bool {
	return a.lossTolerance.enabled && c.nSent > 1 && !c.retransmit &&
		c.since.Add(max(a.rackReoWnd, a.rackMinRTT/4)).Before(a.lossTolerance.deliveredSendTime)
}
