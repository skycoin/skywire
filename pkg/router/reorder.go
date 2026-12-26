// Package router pkg/router/reorder.go c2-net-routing
package router

import (
	"sync"
	"time"
)

// reorderTimeout is how long a gap stays open before it counts as a stall and prompts a
// SACK. It never releases the gap, since skipping would desync the noise stream.
var reorderTimeoutDefault = 1500 * time.Millisecond

// reorderBuffer re-sequences packets from several transports before the noise layer.
type reorderBuffer struct {
	mu      sync.Mutex
	nextSeq uint32            // next expected sequence number
	buf     map[uint32][]byte // out-of-order packets: seq -> payload
	// gapSince is when the current gap opened, zero when caught up. It never releases the gap.
	gapSince time.Time
	// maxGap caps held out-of-order packets. Past it arrivals are dropped and re-requested by
	// SACK, since skipping the gap would corrupt the noise stream.
	maxGap int
}

func newReorderBuffer(maxGap int) *reorderBuffer {
	return &reorderBuffer{
		buf:    make(map[uint32][]byte),
		maxGap: maxGap,
	}
}

// Insert adds a packet and returns the payloads now ready in order. Use InsertOrDrop to
// learn whether it was dropped at maxGap.
func (rb *reorderBuffer) Insert(seq uint32, data []byte) [][]byte {
	delivered, _ := rb.InsertOrDrop(seq, data)
	return delivered
}

// InsertOrDrop is Insert plus whether the buffer was full. A dropped seq must not be SACKed
// as received, or the sender purges it and the stream wedges.
func (rb *reorderBuffer) InsertOrDrop(seq uint32, data []byte) (delivered [][]byte, dropped bool) {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	// Duplicate or late packet — discard
	if seq < rb.nextSeq {
		return nil, false
	}

	// Buffer out-of-order packet
	if seq != rb.nextSeq {
		// At capacity, drop this packet and never skip the gap, which would corrupt the stream.
		// SACK re-requests it.
		if len(rb.buf) >= rb.maxGap {
			return nil, true
		}
		// Make a copy since the underlying packet buffer may be reused
		cp := make([]byte, len(data))
		copy(cp, data)
		rb.buf[seq] = cp

		// Mark when this frontier gap opened, so a stalled leg can be timed for
		// diagnostics / future fast-prune (see below).
		if rb.gapSince.IsZero() {
			rb.gapSince = time.Now()
		}

		// Never skip a gap by time. A hole desyncs the stateful noise AEAD and corrupts the stream,
		// so it closes only when the missing seq arrives.

		return nil, false
	}

	// In-order: deliver this packet and any consecutive buffered packets
	delivered = append(delivered, data)
	rb.nextSeq = seq + 1

	for {
		next, ok := rb.buf[rb.nextSeq]
		if !ok {
			break
		}
		delivered = append(delivered, next)
		delete(rb.buf, rb.nextSeq)
		rb.nextSeq++
	}

	// The frontier advanced, so clear the gap or time the new one from now.
	if len(rb.buf) == 0 {
		rb.gapSince = time.Time{}
	} else {
		rb.gapSince = time.Now()
	}

	return delivered, false
}

// GapAge is how long the current gap has been open, or 0. The data-progress prune uses it
// to tell a stuck receiver from latency skew.
func (rb *reorderBuffer) GapAge() time.Duration {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if rb.gapSince.IsZero() {
		return 0
	}
	return time.Since(rb.gapSince)
}

// Pending returns the number of packets currently buffered out-of-order.
func (rb *reorderBuffer) Pending() int {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return len(rb.buf)
}

// NextSeq returns the next expected sequence number (first not yet delivered in order).
func (rb *reorderBuffer) NextSeq() uint32 {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return rb.nextSeq
}
