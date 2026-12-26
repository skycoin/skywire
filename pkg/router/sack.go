// Package router pkg/router/sack.go c2-net-routing
package router

import (
	"math"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// retxMinAge is the fallback retransmit age when the caller gives no threshold. Legs are
// reliable, so gaps are mostly in flight.
const retxMinAgeDefault = 750 * time.Millisecond

// sackMaxWords bounds the bitmap to the 2048-sequence reorder window. It mirrors
// routing.SACKMaxWords.
const sackMaxWords = 32

// sackTracker builds SACKs covering the whole window, so the sender can purge past a
// frontier gap (#86).
type sackTracker struct {
	mu             sync.Mutex
	begun          bool   // sequence 0 has arrived
	lastContiguous uint32 // means nothing before begun
	highest        uint32 // highest sequence ever recorded (0 = none yet)
	received       map[uint32]bool
	// maxReceived caps the out-of-order set, or a stuck frontier grows it without bound.
	// Refused seqs stay un-SACKed.
	maxReceived int

	// DSACK (RFC 8985 §7.2) reports a sequence received again, so the sender widens its RACK
	// window. Reported once.
	dsackSeq     uint32
	dsackPending bool
}

func newSACKTracker() *sackTracker {
	return &sackTracker{
		received:    make(map[uint32]bool),
		maxReceived: routersettings.ReorderWindow.Int(),
	}
}

// alreadyBuffered reports whether seq is held out of order, to credit a leg's unique
// payload only once.
func (st *sackTracker) alreadyBuffered(seq uint32) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.received[seq]
}

// RecordReceived records that seq has been received. Returns true if this
// created an out-of-order gap (caller should trigger immediate SACK).
func (st *sackTracker) RecordReceived(seq uint32) (gapDetected bool) {
	st.mu.Lock()
	defer st.mu.Unlock()

	if seq > st.highest {
		st.highest = seq
	}

	if st.begun && seq <= st.lastContiguous {
		// Already delivered in order, now arriving again → a duplicate. Report it
		// as a DSACK so the sender learns its retransmit of this seq was spurious.
		st.dsackSeq = seq
		st.dsackPending = true
		return false
	}

	if st.received[seq] {
		// Duplicate of a still-buffered out-of-order seq → same DSACK signal. Not
		// a new gap, so report no gap (the original already opened one).
		st.dsackSeq = seq
		st.dsackPending = true
		return false
	}

	if (st.begun && seq == st.lastContiguous+1) || (!st.begun && seq == 0) {
		// In-order: advance contiguous pointer
		st.begun = true
		st.lastContiguous = seq
		// Drain any consecutive buffered seqs
		for st.received[st.lastContiguous+1] {
			delete(st.received, st.lastContiguous+1)
			st.lastContiguous++
		}
		return false
	}

	// Above the reorder window refuse it, so the map stays bounded. The sender keeps it and the
	// gap is still reported.
	if st.maxReceived > 0 && len(st.received) >= st.maxReceived {
		return true
	}
	st.received[seq] = true
	return true
}

// AdvanceContiguous advances lastContiguous to match the reorder buffer's
// delivery state. This synchronizes the SACK tracker with actual delivery.
func (st *sackTracker) AdvanceContiguous(nextSeq uint32) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if nextSeq > 0 && (!st.begun || nextSeq-1 > st.lastContiguous) {
		st.begun = true
		st.lastContiguous = nextSeq - 1
		// Clean up any received entries that are now contiguous
		for seq := range st.received {
			if seq <= st.lastContiguous {
				delete(st.received, seq)
			}
		}
	}
}

// Ready reports whether a SACK can be sent. Its wire form always acknowledges
// sequence 0, so one sent before that arrived makes the sender forget it.
func (st *sackTracker) Ready() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.begun
}

// GenerateSACK returns the last contiguous seq and a bitmap where word w bit i is
// lastContiguous+1+w*64+i.
func (st *sackTracker) GenerateSACK() (lastContiguous uint32, words []uint64) {
	st.mu.Lock()
	defer st.mu.Unlock()

	lastContiguous = st.lastContiguous
	if st.highest <= lastContiguous {
		return lastContiguous, nil
	}
	span := st.highest - lastContiguous // number of sequences above the contiguous point
	nWords := min(int((span+63)/64), sackMaxWords)
	words = make([]uint64, nWords)
	for w := range nWords {
		for i := range uint32(64) {
			seq := lastContiguous + 1 + uint32(w)*64 + i
			if st.received[seq] {
				words[w] |= 1 << i
			}
		}
	}
	return lastContiguous, words
}

// takeDSACK returns the pending duplicate seq and clears it, so each is reported once.
func (st *sackTracker) takeDSACK() (seq uint32, ok bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.dsackPending {
		return 0, false
	}
	st.dsackPending = false
	return st.dsackSeq, true
}

// retxEntry holds a sent packet awaiting acknowledgment.
type retxEntry struct {
	seq    uint32
	data   []byte
	sentAt time.Time
	// tpID is the transport this seq was last sent on (Nil unknown). A UUID, because leg
	// indices shift on compaction.
	tpID uuid.UUID
	// lastTxAt and retxCount gate re-retransmission, or every SACK resends the same hole and
	// storms.
	lastTxAt  time.Time
	retxCount uint8
	// tried lists the transports this sequence has been sent on since its
	// retransmits last cycled through every ready leg (see TriedTps).
	tried []uuid.UUID
}

// retxBackoffMaxShift caps per-entry backoff at threshold×2^this, bounding waste when the
// RTT is underestimated.
const retxBackoffMaxShiftDefault = 3

// retxBuffer is a bounded buffer of unacknowledged sent packets for
// retransmission on SACK-detected loss.
type retxBuffer struct {
	mu       sync.Mutex
	entries  map[uint32]*retxEntry
	capacity int

	// onAckDelay gets the largest never-retransmitted ack delay per SACK (Karn). Called with
	// rb.mu held, keep it cheap.
	onAckDelay func(time.Duration)
	// onAckDelayTp gets each never-retransmitted ack delay with its transport, for per-leg
	// estimates.
	onAckDelayTp func(uuid.UUID, time.Duration)
	// heldByTp and ackedByTp count unacked and acked bytes per transport, for the send window.
	// Nil is unknown.
	heldByTp  map[uuid.UUID]int64
	ackedByTp map[uuid.UUID]uint64
}

func newRetxBuffer(capacity int) *retxBuffer {
	return &retxBuffer{
		entries:   make(map[uint32]*retxEntry),
		capacity:  capacity,
		heldByTp:  make(map[uuid.UUID]int64),
		ackedByTp: make(map[uuid.UUID]uint64),
	}
}

// Store keeps a packet for retransmission, evicting the lowest seq when full, which the
// receiver has flushed past.
func (rb *retxBuffer) Store(seq uint32, data []byte, tpID uuid.UUID) bool {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	if len(rb.entries) >= rb.capacity {
		var lowest uint32
		first := true
		for s := range rb.entries {
			if first || s < lowest {
				lowest, first = s, false
			}
		}
		if !first {
			if e := rb.entries[lowest]; e != nil {
				rb.subHeld(e.tpID, len(e.data))
			}
			delete(rb.entries, lowest)
		}
	}

	cp := make([]byte, len(data))
	copy(cp, data)
	rb.entries[seq] = &retxEntry{
		seq:    seq,
		data:   cp,
		sentAt: time.Now(),
		tpID:   tpID,
	}
	rb.heldByTp[tpID] += int64(len(cp))
	return true
}

// subHeld releases n bytes from tp's in-flight accounting. Caller holds rb.mu.
func (rb *retxBuffer) subHeld(tp uuid.UUID, n int) {
	if v := rb.heldByTp[tp] - int64(n); v > 0 {
		rb.heldByTp[tp] = v
	} else {
		delete(rb.heldByTp, tp)
	}
}

// acked retires a purged entry: its bytes leave the leg's in-flight and join
// the leg's delivered total. Caller holds rb.mu.
func (rb *retxBuffer) acked(e *retxEntry) {
	rb.subHeld(e.tpID, len(e.data))
	rb.ackedByTp[e.tpID] += uint64(len(e.data))
}

// HeldBytes returns, for each transport id, the bytes still unacknowledged
// that last rode it — the leg's real in-flight. One lock for the whole set.
func (rb *retxBuffer) HeldBytes(ids []uuid.UUID) []int64 {
	out := make([]int64, len(ids))
	rb.mu.Lock()
	for i, id := range ids {
		out[i] = rb.heldByTp[id]
	}
	rb.mu.Unlock()
	return out
}

// AckedBytes returns the cumulative bytes the peer's SACKs have acknowledged
// on transport tp.
func (rb *retxBuffer) AckedBytes(tp uuid.UUID) uint64 {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return rb.ackedByTp[tp]
}

// SetTpID re-tags seq's last-send transport (a retransmit moved it). No-op for
// a seq no longer held.
func (rb *retxBuffer) SetTpID(seq uint32, tpID uuid.UUID) {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if e, ok := rb.entries[seq]; ok && e.tpID != tpID {
		rb.subHeld(e.tpID, len(e.data))
		rb.heldByTp[tpID] += int64(len(e.data))
		if e.tpID != uuid.Nil && !slices.Contains(e.tried, e.tpID) {
			e.tried = append(e.tried, e.tpID)
		}
		e.tpID = tpID
	}
}

// TriedTps returns the transports seq has been sent on in this retransmit
// cycle, the current one last. Nil for a seq no longer held.
func (rb *retxBuffer) TriedTps(seq uint32) []uuid.UUID {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	e, ok := rb.entries[seq]
	if !ok {
		return nil
	}
	out := make([]uuid.UUID, 0, len(e.tried)+1)
	for _, id := range e.tried {
		if id != e.tpID {
			out = append(out, id)
		}
	}
	return append(out, e.tpID)
}

// RetxCycleRestart starts a new retransmit cycle for seq: every ready leg has
// been tried, so only the transport of the latest send stays on the list.
func (rb *retxBuffer) RetxCycleRestart(seq uint32) {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if e, ok := rb.entries[seq]; ok {
		e.tried = nil
	}
}

// HeldSeqsOnTps returns held seqs last sent on tps, ascending, including unknown
// transports.
func (rb *retxBuffer) HeldSeqsOnTps(tps map[uuid.UUID]bool) []uint32 {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	seqs := make([]uint32, 0, len(rb.entries))
	for seq, e := range rb.entries {
		if e.tpID == uuid.Nil || tps[e.tpID] {
			seqs = append(seqs, seq)
		}
	}
	slices.Sort(seqs)
	return seqs
}

// ProcessSACK purges acked entries, above gaps too (#86), and returns holes older than
// threshold (0 uses retxMinAge).
func (rb *retxBuffer) ProcessSACK(lastContiguous uint32, words []uint64, threshold time.Duration) []uint32 {
	retx, _ := rb.ProcessSACKWith(lastContiguous, words, threshold, nil)
	return retx
}

// ProcessSACKWith judges each hole by thresholdFor its leg. deferredYoung counts those only
// the group would resend.
func (rb *retxBuffer) ProcessSACKWith(lastContiguous uint32, words []uint64, threshold time.Duration, thresholdFor func(uuid.UUID) time.Duration) (retransmit []uint32, deferredYoung int) {
	if threshold <= 0 {
		threshold = routersettings.RackRetxMinAge.Duration()
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()

	// Ack-delay sampling (see onAckDelay): the largest send→ack delay among the
	// never-retransmitted entries this SACK purges.
	var ackDelayMax time.Duration
	sampleNow := time.Now()
	sample := func(e *retxEntry) time.Duration {
		if e.retxCount != 0 {
			return 0
		}
		d := sampleNow.Sub(e.sentAt)
		if d > ackDelayMax {
			ackDelayMax = d
		}
		return d
	}
	// sampleLeg feeds per-leg delays, only for newly acked frames, each timed from its own
	// send.
	sampleLeg := func(e *retxEntry, d time.Duration) {
		if d <= 0 || rb.onAckDelayTp == nil || e.tpID == uuid.Nil {
			return
		}
		rb.onAckDelayTp(e.tpID, d)
	}

	// Only the entry at the frontier is a per-leg sample. Those behind it were purged on its
	// schedule.
	for seq, e := range rb.entries {
		if seq <= lastContiguous {
			d := sample(e)
			if seq == lastContiguous {
				sampleLeg(e, d)
			}
			rb.acked(e)
			delete(rb.entries, seq)
		}
	}

	// Retransmit unset bits only when overdue since the last send, with backoff, marked under
	// rb.mu. Higher seqs stay.
	now := time.Now()
	for w, word := range words {
		base := lastContiguous + 1 + uint32(w)*64
		for i := range uint32(64) {
			checkSeq := base + i
			if word&(1<<i) != 0 {
				if e, ok := rb.entries[checkSeq]; ok {
					// A set bit purges its entry, so an entry we still hold with its
					// bit set is one THIS SACK first reports: a per-leg sample.
					sampleLeg(e, sample(e))
					rb.acked(e)
					delete(rb.entries, checkSeq)
				}
			} else if e, ok := rb.entries[checkSeq]; ok {
				ref := e.sentAt
				if e.lastTxAt.After(ref) {
					ref = e.lastTxAt
				}
				shift := e.retxCount
				if shift > uint8(routersettings.RackRetxBackoffMaxShift.Int()) { //nolint:gosec
					shift = uint8(routersettings.RackRetxBackoffMaxShift.Int()) //nolint:gosec
				}
				// Judge the hole against its own leg's delay, or an in-flight frame is duplicated. A later
				// SACK or RACK catches it.
				th := threshold
				legTh := time.Duration(0)
				if thresholdFor != nil && e.tpID != uuid.Nil {
					if t := thresholdFor(e.tpID); t > 0 {
						legTh, th = t, t
					}
				}
				age := now.Sub(ref)
				switch {
				case age >= th<<shift:
					retransmit = append(retransmit, checkSeq)
					e.lastTxAt = now
					if e.retxCount < math.MaxUint8 {
						e.retxCount++
					}
				case legTh > threshold && age >= threshold<<shift:
					// Overdue on the group's clock, young on its own leg's.
					deferredYoung++
				}
			}
		}
	}

	if ackDelayMax > 0 && rb.onAckDelay != nil {
		rb.onAckDelay(ackDelayMax)
	}

	return retransmit, deferredYoung
}

// MaxSeq returns the highest unacked seq, which a tail-loss probe re-sends.
func (rb *retxBuffer) MaxSeq() (uint32, bool) {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if len(rb.entries) == 0 {
		return 0, false
	}
	var max uint32
	first := true
	for s := range rb.entries {
		if first || s > max {
			max, first = s, false
		}
	}
	return max, true
}

// Get returns the stored payload for a given sequence number, or nil.
func (rb *retxBuffer) Get(seq uint32) []byte {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	if entry, ok := rb.entries[seq]; ok {
		return entry.data
	}
	return nil
}

// SentAt returns when seq was first sent. ok is false once it is acked or purged.
func (rb *retxBuffer) SentAt(seq uint32) (time.Time, bool) {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	if entry, ok := rb.entries[seq]; ok {
		return entry.sentAt, true
	}
	return time.Time{}, false
}

// SentInfo is SentAt plus the last transport, so overdueness is judged by that leg's RTT,
// not the fastest.
func (rb *retxBuffer) SentInfo(seq uint32) (time.Time, uuid.UUID, bool) {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	if entry, ok := rb.entries[seq]; ok {
		return entry.sentAt, entry.tpID, true
	}
	return time.Time{}, uuid.Nil, false
}

// Len returns current buffer occupancy.
func (rb *retxBuffer) Len() int {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return len(rb.entries)
}

// Seqs returns every held seq ascending, for the demote-time flush, so the lowest gap heals
// first (#86).
func (rb *retxBuffer) Seqs() []uint32 {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	out := make([]uint32, 0, len(rb.entries))
	for s := range rb.entries {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// Stats returns held count and seq range (0,0 empty), showing if the sender still holds a
// stuck frontier seq.
func (rb *retxBuffer) Stats() (held int, minSeq, maxSeq uint32) {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	held = len(rb.entries)
	if held == 0 {
		return 0, 0, 0
	}
	first := true
	for s := range rb.entries {
		if first {
			minSeq, maxSeq, first = s, s, false
			continue
		}
		if s < minSeq {
			minSeq = s
		}
		if s > maxSeq {
			maxSeq = s
		}
	}
	return held, minSeq, maxSeq
}
