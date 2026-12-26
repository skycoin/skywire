// Package router pkg/router/fec_mux.go c2-net-routing — wiring the systematic Cauchy-RS erasure
//
// FEC in the packet mux (#4270), R repair frames per K data frames. It codes sealed wire
// frames, so repairs reveal only ciphertext and need no nonce of their own.
package router

import (
	"encoding/binary"
	"sync"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// FEC block geometry, any K of K+R recovers K. 8+2 covers about one slow or dead leg of 4-8
// at 25% overhead.
const (
	fecDefaultKDefault = 8
	fecDefaultRDefault = 2
	fecLenPrefix       = 2 // uint16 BE frame length inside each symbol
	// fecMaxSymLen caps the per-block symbol length, sized to the longest frame plus prefix. A
	// larger frame is stored empty rather than corrupting the block.
	fecMaxSymLen = 65535
)

// fecRepairFrame is one repair symbol for slot K+idx. symLen is what the receiver needs to
// size the block.
type fecRepairFrame struct {
	blockID uint32
	idx     uint8
	symLen  int
	symbol  []byte // exactly symLen bytes
}

// symbolize length-prefixes and zero-pads a frame to symLen.
// Returns (symbol, true); (nil, false) if the payload is too large to code.
func symbolize(payload []byte, symLen int) ([]byte, bool) {
	if len(payload) > symLen-fecLenPrefix {
		return nil, false
	}
	sym := make([]byte, symLen)
	binary.BigEndian.PutUint16(sym, uint16(len(payload))) //nolint:gosec
	copy(sym[fecLenPrefix:], payload)
	return sym, true
}

// desymbolize recovers the original plaintext from a decoded symbol by reading
// its length prefix. Returns nil on a corrupt/over-long prefix.
func desymbolize(sym []byte) []byte {
	if len(sym) < fecLenPrefix {
		return nil
	}
	n := int(binary.BigEndian.Uint16(sym))
	if n > len(sym)-fecLenPrefix {
		return nil
	}
	out := make([]byte, n)
	copy(out, sym[fecLenPrefix:fecLenPrefix+n])
	return out
}

// --- sender: fecStriper ---

// fecStriper groups data frames into blocks by seq and emits repairs. Seqs must be
// contiguous. It is safe for concurrent Add.
type fecStriper struct {
	mu     sync.Mutex
	k, r   int
	frames [][]byte // K slots of RAW frame bytes (copied); nil = empty
	maxLen int      // longest raw frame in the block currently filling
	block  uint32   // blockID currently filling
	filled int      // count of non-nil slots in the current block
	inited bool
}

func newFECStriper(k, r int) *fecStriper {
	if newFECBlockCoder(k, r, 1) == nil { // validate dims (symLen picked per block)
		return nil
	}
	return &fecStriper{k: k, r: r, frames: make([][]byte, k)}
}

// Add feeds one data frame and returns the R repairs when its block completes, else nil.
// Symbols are sized to the block's longest frame.
func (s *fecStriper) Add(seq uint32, frame []byte) []fecRepairFrame {
	s.mu.Lock()
	defer s.mu.Unlock()

	blk := seq / uint32(s.k)      //nolint:gosec
	idx := int(seq % uint32(s.k)) //nolint:gosec

	if !s.inited {
		s.block = blk
		s.inited = true
	}
	// A seq jump (should not happen with contiguous writeSeq) resets to the new
	// block to avoid mixing frames across blocks.
	if blk != s.block {
		s.reset(blk)
	}

	if len(frame) > fecMaxSymLen-fecLenPrefix {
		frame = nil // defensive: un-codable, stand in an empty frame
	}
	cp := make([]byte, len(frame))
	copy(cp, frame)
	if s.frames[idx] == nil {
		s.filled++
	}
	s.frames[idx] = cp
	if len(cp) > s.maxLen {
		s.maxLen = len(cp)
	}

	if s.filled < s.k {
		return nil
	}
	// Block complete → adaptive symbol length = longest frame + prefix.
	symLen := s.maxLen + fecLenPrefix
	syms := make([][]byte, s.k)
	for i, f := range s.frames {
		sym, _ := symbolize(f, symLen) // fits: len(f) <= maxLen == symLen-prefix
		syms[i] = sym
	}
	coder := newFECBlockCoder(s.k, s.r, symLen)
	repair, err := coder.Encode(syms)
	if err != nil {
		s.reset(blk + 1)
		return nil
	}
	frames := make([]fecRepairFrame, s.r)
	for i := 0; i < s.r; i++ {
		frames[i] = fecRepairFrame{blockID: blk, idx: uint8(i), symLen: symLen, symbol: repair[i]}
	}
	s.reset(blk + 1)
	return frames
}

// reset clears the fill state for the next block. Caller holds s.mu.
func (s *fecStriper) reset(nextBlock uint32) {
	for i := range s.frames {
		s.frames[i] = nil
	}
	s.filled = 0
	s.maxLen = 0
	s.block = nextBlock
}

// --- receiver: fecReassembler ---

// fecBlockState holds one block's raw frames and repairs. symLen is learned from the first
// repair and data is symbolized only at decode.
type fecBlockState struct {
	rawData       [][]byte // K slots of raw received frame bytes; nil = absent
	repair        [][]byte // R slots of repair symbols (symLen bytes); nil = absent
	dataPresent   []bool   // K
	repairPresent []bool   // R
	got           int      // count of present data + present repair slots
	symLen        int      // block's adaptive symbol length (0 until a repair arrives)
}

// fecReassembler keeps a bounded window of recent blocks to rebuild a missing seq from any K
// symbols. It is safe for concurrent use.
type fecReassembler struct {
	mu     sync.Mutex
	k, r   int
	blocks map[uint32]*fecBlockState
	// lowBlock is the oldest block still retained; blocks below it are evicted.
	lowBlock uint32
	haveLow  bool
}

// fecWindowBlocks bounds retained blocks. 64 blocks * (K+R) * up-to-64KiB is the
// worst case — ample for reorder depths in practice.
const fecWindowBlocks = 64

func newFECReassembler(k, r int) *fecReassembler {
	if newFECBlockCoder(k, r, 1) == nil { // validate dims (symLen picked per block)
		return nil
	}
	return &fecReassembler{
		k:      k,
		r:      r,
		blocks: make(map[uint32]*fecBlockState),
	}
}

func (f *fecReassembler) blockFor(blk uint32) *fecBlockState {
	bs := f.blocks[blk]
	if bs == nil {
		bs = &fecBlockState{
			rawData:       make([][]byte, f.k),
			repair:        make([][]byte, f.r),
			dataPresent:   make([]bool, f.k),
			repairPresent: make([]bool, f.r),
		}
		f.blocks[blk] = bs
		if !f.haveLow || blk < f.lowBlock {
			f.lowBlock = blk
			f.haveLow = true
		}
		f.evict()
	}
	return bs
}

// evict drops blocks older than the retention window. Caller holds f.mu.
func (f *fecReassembler) evict() {
	if len(f.blocks) <= fecWindowBlocks {
		return
	}
	// find current max block to anchor the window
	var maxBlk uint32
	for b := range f.blocks {
		if b > maxBlk {
			maxBlk = b
		}
	}
	if maxBlk < fecWindowBlocks {
		return
	}
	cutoff := maxBlk - fecWindowBlocks + 1
	for b := range f.blocks {
		if b < cutoff {
			delete(f.blocks, b)
		}
	}
}

// RecordData copies a received data frame's raw bytes at its seq. symLen need not be known
// yet.
func (f *fecReassembler) RecordData(seq uint32, frame []byte) {
	blk := seq / uint32(f.k)      //nolint:gosec
	idx := int(seq % uint32(f.k)) //nolint:gosec
	f.mu.Lock()
	defer f.mu.Unlock()
	bs := f.blockFor(blk)
	if !bs.dataPresent[idx] {
		bs.dataPresent[idx] = true
		bs.got++
		cp := make([]byte, len(frame))
		copy(cp, frame)
		bs.rawData[idx] = cp
	}
}

// RecordRepair notes a received repair symbol (and the block's adaptive symLen,
// which every repair for the block carries) for later reconstruction.
func (f *fecReassembler) RecordRepair(blk uint32, idx uint8, symLen int, symbol []byte) {
	if int(idx) >= f.r || symLen <= fecLenPrefix || len(symbol) != symLen {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	bs := f.blockFor(blk)
	bs.symLen = symLen
	if !bs.repairPresent[idx] {
		bs.repairPresent[idx] = true
		bs.got++
		cp := make([]byte, symLen)
		copy(cp, symbol)
		bs.repair[idx] = cp
	}
}

// Reconstruct rebuilds a missing seq when its block has K symbols and a repair. It works on
// copies and leaves the block unchanged.
func (f *fecReassembler) Reconstruct(seq uint32) ([]byte, bool) {
	blk := seq / uint32(f.k)      //nolint:gosec
	idx := int(seq % uint32(f.k)) //nolint:gosec
	f.mu.Lock()
	defer f.mu.Unlock()
	bs := f.blocks[blk]
	if bs == nil || bs.symLen == 0 || bs.got < f.k || bs.dataPresent[idx] {
		return nil, false
	}
	symLen := bs.symLen
	// Copy the symbols, since Decode solves in place and would corrupt them for a later sibling
	// reconstruction.
	recv := make([][]byte, f.k+f.r)
	present := make([]bool, f.k+f.r)
	for i := 0; i < f.k; i++ {
		if bs.dataPresent[i] {
			sym, ok := symbolize(bs.rawData[i], symLen)
			if !ok { // a stored frame longer than this block's symLen: inconsistent
				return nil, false
			}
			recv[i] = sym
			present[i] = true
		} else {
			recv[i] = make([]byte, symLen)
		}
	}
	for i := 0; i < f.r; i++ {
		if bs.repairPresent[i] {
			cp := make([]byte, symLen)
			copy(cp, bs.repair[i])
			recv[f.k+i] = cp
			present[f.k+i] = true
		} else {
			recv[f.k+i] = make([]byte, symLen)
		}
	}
	coder := newFECBlockCoder(f.k, f.r, symLen)
	if coder == nil {
		return nil, false
	}
	data, err := coder.Decode(recv, present)
	if err != nil {
		return nil, false
	}
	// Do not mark decoded siblings present, or a later Reconstruct would skip them.
	return desymbolize(data[idx]), true
}

// --- routeMux integration (see route_mux.go fec* fields) ---

// fecInit builds the striper and reassembler when CapFEC is negotiated. Bad dimensions
// disable FEC.
func (m *routeMux) fecInit() {
	m.fecStriper = newFECStriper(m.knInt(routersettings.FECK), m.knInt(routersettings.FECR))
	m.fecReassembler = newFECReassembler(m.knInt(routersettings.FECK), m.knInt(routersettings.FECR))
	if m.fecStriper == nil || m.fecReassembler == nil {
		m.fecStriper = nil
		m.fecReassembler = nil
		m.fecEnabled = false
	}
}

// fecOnSend feeds one on-wire (post-seal) data-frame payload to the striper and
// queues any repair frames the completed block produced. Called from wrapPayload.
func (m *routeMux) fecOnSend(seq uint32, wire []byte) {
	if !m.fecEnabled || m.fecStriper == nil {
		return
	}
	// With one active leg FEC is pure overhead, so skip it. The striper realigns when a second
	// leg joins.
	if m.activeLegCount() < 2 {
		return
	}
	frames := m.fecStriper.Add(seq, wire)
	if len(frames) == 0 {
		return
	}
	m.fecRepairMu.Lock()
	m.fecRepairQ = append(m.fecRepairQ, frames...)
	m.fecRepairMu.Unlock()
}

// fecStripeActive reports whether the per-leg block cap applies, with FEC on and at least 2
// active legs.
func (m *routeMux) fecStripeActive() bool {
	return m.fecEnabled && m.fecStriper != nil && m.activeLegCount() >= 2
}

// fecStripeSyncLocked resets the per-block leg counts when the FEC block rolls
// over. Caller holds fecStripeMu.
func (m *routeMux) fecStripeSyncLocked(block uint32) {
	if block != m.fecStripeBlock || m.fecStripeUsed == nil {
		m.fecStripeBlock = block
		m.fecStripeUsed = make(map[int]int)
	}
}

// fecStripeReassign picks another leg when idx already holds R frames of this block, so a
// stalled leg stays recoverable. ok=false keeps idx and never fails a send.
func (m *routeMux) fecStripeReassign(legs []groupLeg, idx int) (int, bool) {
	if !m.fecStripeActive() || idx < 0 || idx >= len(legs) {
		return idx, false
	}
	block := m.writeSeq.Load() / uint32(m.knInt(routersettings.FECK)) //nolint:gosec
	m.fecStripeMu.Lock()
	defer m.fecStripeMu.Unlock()
	m.fecStripeSyncLocked(block)
	if m.fecStripeUsed[idx] < m.knInt(routersettings.FECR) {
		return idx, false // the raw pick still has room this block
	}
	// idx is full, so search round-robin past it, to spread blocks over the legs.
	n := len(legs)
	for off := 1; off <= n; off++ {
		j := (idx + off) % n
		if j == idx {
			continue
		}
		tp := legs[j].tp
		if tp == nil || tp.Closed() || !m.legReadyAt(j) {
			continue
		}
		if m.fecStripeUsed[j] < m.knInt(routersettings.FECR) {
			return j, true
		}
	}
	return idx, false // every alive-ready leg is block-full; keep the pick
}

// fecStripeUse records a data frame committed to leg idx in this block, for the per-leg cap.
func (m *routeMux) fecStripeUse(idx int) {
	if !m.fecStripeActive() || idx < 0 {
		return
	}
	block := m.writeSeq.Load() / uint32(m.knInt(routersettings.FECK)) //nolint:gosec
	m.fecStripeMu.Lock()
	m.fecStripeSyncLocked(block)
	m.fecStripeUsed[idx]++
	m.fecStripeMu.Unlock()
}

// fecDrainRepairs returns and clears the queued repair frames for the send loop.
func (m *routeMux) fecDrainRepairs() []fecRepairFrame {
	if !m.fecEnabled {
		return nil
	}
	m.fecRepairMu.Lock()
	q := m.fecRepairQ
	m.fecRepairQ = nil
	m.fecRepairMu.Unlock()
	return q
}

// fecOnRecvData records a pre-open data payload for later reconstruction. deliverData calls
// it before open.
func (m *routeMux) fecOnRecvData(seq uint32, wire []byte) {
	if !m.fecEnabled || m.fecReassembler == nil {
		return
	}
	m.fecReassembler.RecordData(seq, wire)
}

// fecOnRecvRepair records a repair symbol and returns any plaintext frames now deliverable
// in order.
func (m *routeMux) fecOnRecvRepair(blockID uint32, idx uint8, symLen int, symbol []byte) [][]byte {
	if !m.fecEnabled || m.fecReassembler == nil || m.reorderBuf == nil {
		return nil
	}
	m.fecReassembler.RecordRepair(blockID, idx, symLen, symbol)
	startSeq := m.reorderBuf.NextSeq()
	delivered := m.fecTryAdvance()
	if m.deliveryCRC && len(delivered) > 0 {
		delivered = m.verifyDelivered(startSeq, delivered)
	}
	return delivered
}

// fecTryAdvance rebuilds frontier gaps and returns the newly deliverable plaintext frames.
// One that fails to open is left for a retransmit.
func (m *routeMux) fecTryAdvance() [][]byte {
	if !m.fecEnabled || m.fecReassembler == nil || m.reorderBuf == nil {
		return nil
	}
	var out [][]byte
	for {
		next := m.reorderBuf.NextSeq()
		wire, ok := m.fecReassembler.Reconstruct(next)
		if !ok {
			break
		}
		data := wire
		if m.open != nil {
			pt, err := m.open(next, wire)
			if err != nil {
				if m.logger != nil {
					m.logger.WithError(err).Tracef("FEC-reconstructed seq %d failed open; not delivering", next)
				}
				break
			}
			data = pt
		}
		delivered := m.reorderBuf.Insert(next, data)
		if len(delivered) == 0 {
			break
		}
		m.fecReconstructs.Add(1)
		out = append(out, delivered...)
		if m.sackEnabled && m.sackTracker != nil {
			m.sackTracker.AdvanceContiguous(m.reorderBuf.NextSeq())
		}
	}
	return out
}

// fecRepairsPending reports whether fecDrainRepairs would return frames.
func (m *routeMux) fecRepairsPending() bool {
	m.fecRepairMu.Lock()
	defer m.fecRepairMu.Unlock()
	return len(m.fecRepairQ) > 0
}
