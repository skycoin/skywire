// Package router pkg/router/route_mux.go c2-net-routing
package router

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// LegStats is a snapshot of one mux leg's cumulative counters since group creation, in legs
// order. Take two snapshots for rates.
type LegStats struct {
	// Index in the legs slice, stable for the group's life, usable for runtime add and remove.
	Index int
	// SentBytes / SentPackets are what THIS leg carried outbound.
	SentBytes   uint64
	SentPackets uint64
	// What this leg carried inbound, resolved from the reverse rule's KeyRouteID, not what the
	// peer says it sent.
	RecvBytes   uint64
	RecvPackets uint64
	// PayloadBytes is unique in-order payload, each seq counted once on its first leg, so
	// legs sum to the transfer size.
	PayloadBytes uint64
	// DupBytes is inbound duplicates (spurious retransmits) and RepairBytes is FEC repair, which
	// with PayloadBytes decompose RecvBytes.
	DupBytes    uint64
	RepairBytes uint64
	// Retransmits counts SACK retransmits this leg carried. A high ratio to sent packets marks
	// a lossy leg.
	Retransmits uint64
	// GoodputUpBps and GoodputDownBps are EWMA sent and received bytes per second over the
	// telemetry window, 0 until a second sample. Sampled in snapshotLegs.
	GoodputUpBps   float64
	GoodputDownBps float64
	// GoodputBps is GoodputUpBps+GoodputDownBps, kept for callers wanting one figure.
	GoodputBps float64
}

const (
	// goodputEWMAAlpha weights the newest goodput sample in the per-leg
	// bytes/sec EWMA (snapshotLegs). Higher = more responsive, noisier.
	goodputEWMAAlpha = 0.4
	// goodputMinSampleNano is the minimum sample window, so observers close together do not
	// compute spurious spikes.
	goodputMinSampleNano = int64(250 * time.Millisecond)
	// capacityColdFloorFrac is a just-promoted leg's floor share of the fastest leg's weight
	// under WeightModeCapacity, enough to prove goodput without a large gap.
	capacityColdFloorFrac = 0.15
)

// muxLeg is the mux's whole record of one leg. A pointer to it names the leg
// across a removal or a primary swap, which an index does not.
type muxLeg struct {
	legCounters
	// id is the leg's first-hop transport ID, uuid.Nil when the mux was not told.
	id uuid.UUID
	// ready is set once the peer is known to have the leg's rule. Leg 0 is
	// always ready. Guarded by legMu.
	ready bool
	// standby keeps the leg installed but out of the send set. Leg 0 is never
	// standby. Guarded by legMu.
	standby bool
	// group is the shared-bottleneck group id (RFC 8382), a leg index, or
	// noLegGroup when the leg is its own group. Guarded by legMu.
	group int
}

// noLegGroup marks a leg with no recorded shared-bottleneck group.
const noLegGroup = -1

type legCounters struct {
	sentBytes   atomic.Uint64 // atomic
	sentPackets atomic.Uint64 // atomic
	recvBytes   atomic.Uint64 // atomic
	recvPackets atomic.Uint64 // atomic
	// lastRecvNano is when this leg last delivered an inbound frame (UnixNano,
	// 0 = never): the evidence sackLeg reads to keep SACKs off a dead leg.
	lastRecvNano atomic.Int64
	retransmits  atomic.Uint64 // atomic
	// payloadBytes is unique payload, each seq credited to the leg it first arrived on, so the
	// per-leg sum equals the transfer size.
	payloadBytes atomic.Uint64 // atomic
	// dupBytes is inbound duplicate data (spurious retransmits) and repairBytes is inbound FEC
	// repair frames.
	dupBytes    atomic.Uint64 // atomic
	repairBytes atomic.Uint64 // atomic
	// lastTotalBytes is sent+recv at the last capacity rebuild, for recent throughput.
	// Touched only under legMu.
	lastTotalBytes uint64
	// Goodput EWMA state for snapshotLegs, apart from lastTotalBytes so samplers do not disturb
	// each other. Touched under legMu.
	lastRateSentBytes uint64
	lastRateRecvBytes uint64
	lastRateNano      int64
	goodputUpBps      float64
	goodputDownBps    float64
	// ECF per-leg state, updated under legMu. RTT and jitter are over the end-to-end feedback
	// delay, max(first-hop RTT, send-to-ack delay).
	ecfLastSentBytes uint64
	// ecfLastAckedBytes is bytes SACKed at the last ECF refresh. The delta is delivery rate,
	// which sizes the send window.
	ecfLastAckedBytes uint64
	// ecfLastAckedNano is when a refresh last saw new acks. ecfCwndBytes is the window it
	// proved, kept when none are seen.
	ecfLastAckedNano int64
	ecfCwndBytes     float64
	// ecfDelivBps is an EWMA of delivery rate in bytes/s for the outclassed-leg gate. With no
	// ack for over 1s it folds in 0 so a silent leg decays.
	ecfDelivBps float64
	ecfRttMs    float64
	ecfJitterMs float64
	// ecfRttMinMs is the running minimum RTT that seeds cwndBytes and detects congestion. It
	// creeps up (ecfRttMinCreep) so a stale floor does not stick.
	ecfRttMinMs float64
	// ecfHopRttMinMs is the running minimum first-hop latency, which our window cannot inflate,
	// so it caps the BDP baseline (see refreshLegWindows).
	ecfHopRttMinMs float64
	// probeBasisBits is the delay basis when ruled outclassed (0 if not). Such a leg carries at
	// most LegProbeBytes per window (probeWinNano, probeWinBytes). All atomic.
	probeBasisBits atomic.Uint64 // atomic (float64 bits)
	probeWinNano   atomic.Int64  // atomic
	probeWinBytes  atomic.Uint64 // atomic
}

// routeMux holds mux sequencing, reordering, SACK and transport selection. It is an
// optional RouteGroup field, nil if mux is not negotiated.
type routeMux struct {
	logger *logging.Logger

	// Sequence numbering for outgoing packets
	writeSeq atomic.Uint32 // atomic: next outgoing sequence number
	tpIndex  atomic.Uint32 // atomic: round-robin fallback index for transport selection

	// ctrlSeq numbers in-band control frames (mux_control_frame.go) in a reserved band, so
	// they never use writeSeq or enter the reorder or SACK space.
	ctrlSeq atomic.Uint32

	// RACK-TLP and DSACK state (rack_tlp.go). tlpProbeCount is bounded so a dead tail does not
	// probe forever, and DSACK widens rackFactorMilli. All atomic.
	lastSendNano    atomic.Int64
	tlpProbeCount   atomic.Int32
	rackFactorMilli atomic.Int64
	lastAckedContig atomic.Uint32 // atomic: highest SACK lastContiguous seen (ack-progress edge for TLP reset)
	// ackDelayMilli is the send-to-ack delay EWMA x1000 (0 = none). Under load queuing
	// dominates, so rackThreshold takes the max with idle RTT. Atomic.
	ackDelayMilli atomic.Int64
	// ackDelayByTp is that EWMA per leg. The group value is dominated by fast legs, so slow-leg
	// frames would read as lost (rackThresholdFor).
	ackDelayByTp   map[uuid.UUID]*ackDelayEst
	ackDelayByTpMu sync.Mutex
	// sbdFoldNano limits each leg to one delay sample per SBDSampleInterval.
	// Guarded by ackDelayByTpMu.
	sbdFoldNano map[uuid.UUID]int64
	// onLegDelaySample gets per-leg send-to-ack samples in ms so SBD rules within seconds
	// (foldLegDelaySample). Set once before traffic, nil in unit tests.
	onLegDelaySample func(uuid.UUID, float64)

	// legE2EByTp is each leg's end-to-end latency in ms, since first-hop RTT hides a slow route
	// and makes loss detectors resend in-flight frames. Guarded by legE2EMu.
	legE2EByTp map[uuid.UUID]float64
	legE2EMu   sync.RWMutex

	// windowCh wakes a writer in waitSendWindow when a SACK may free window. The counters track
	// waits and timeouts.
	windowCh           chan struct{}
	sendWindowWaits    atomic.Uint64
	sendWindowTimeouts atomic.Uint64

	// reorderDrops counts packets dropped at maxGap. Non-zero means a leg likely died and they
	// await the sender's retransmit. Atomic.
	reorderDrops atomic.Uint64

	// lastSACKNano rate-limits SACKs, since latency skew makes nearly every packet out of
	// order. UnixNano, atomic.
	lastSACKNano atomic.Int64

	// Atomic loss-recovery counters, shown as `recovery` in visor state, so both ends of a
	// reorder wedge can be read from either end.
	retxSkippedMissing atomic.Uint64
	// retxReqSACK, HOL and Flush count sequences each retransmit path asked for, so a storm
	// names its source.
	retxReqSACK  atomic.Uint64
	retxReqHOL   atomic.Uint64
	retxReqFlush atomic.Uint64
	// retxDeferredYoung counts SACK holes not resent because the frame is younger than its
	// leg's delay basis times the reorder factor.
	retxDeferredYoung atomic.Uint64
	retxSendErrors    atomic.Uint64
	tlpProbes         atomic.Uint64
	sacksRecv         atomic.Uint64
	lastSACKRecvNano  atomic.Int64
	sacksSent         atomic.Uint64
	sackSendErrors    atomic.Uint64
	lastSACKSentNano  atomic.Int64

	// knobHolder holds the group's router knobs (settings_group.go), shared with the RouteGroup
	// so `route settings --app` reaches both.
	knobHolder *routersettings.Holder

	// Incoming packet reordering
	reorderBuf *reorderBuffer

	// Adaptive transport weighting based on latency
	tpSelector *transportSelector

	// SACK retransmission
	sackEnabled bool         // true when both peers advertised CapSACK
	sackTracker *sackTracker // receiver: tracks received seqs for SACK generation
	retxBuf     *retxBuffer  // sender: holds unACKed packets for retransmission

	// HoL retransmit (hol_retx.go), enabled when both ends advertise CapHOLRetx (implies
	// sackEnabled). holSACKNano is separate from lastSACKNano so they do not clash.
	holRetxEnabled bool
	holRetx        *holRetxTracker
	holSACKNano    atomic.Int64 // atomic: UnixNano of the last proactive HoL SACK we sent

	// legStateEnabled means both advertised CapLegState, so park/promote is mirrored to the
	// peer, which otherwise stripes onto parked legs.
	legStateEnabled bool

	// legRehomeEnabled means both advertised CapLegRehome, so a standby chain can move in as a
	// leg (leg_rehome.go). Else RehomeStandbyLeg returns ErrRehomeUnsupported.
	legRehomeEnabled bool

	// deliveryCRC means both ends agreed on CRC32C over (seq || payload), see delivery_crc.go.
	// groupPort only labels the once-per-group mismatch log.
	deliveryCRC bool
	groupPort   routing.Port
	// onDeliveryCorrupt runs once, on the first mismatch.
	onDeliveryCorrupt func()
	deliveryCorrupt   atomic.Bool

	// CapUniDir send selection (unidir.go). Initiator uses the direct leg and acceptor the
	// multihop legs, swapped by flipped. Guarded by legMu.
	directional bool
	flipped     bool
	initiator   bool
	dstPK       cipher.PubKey
	srcPK       cipher.PubKey
	// flipPin is the manual pin (setFlipPin): 0 leaves the controller in charge, else it forces
	// the mapping. Guarded by legMu.
	flipPin byte
	// Flip-controller hysteresis state (see unidir.go unidirFlipTick). Touched
	// ONLY by the single unidir-flip loop goroutine, so no lock of their own.
	flipUpHits   int
	flipDownHits int
	flipCooldown int

	// Per-frame noise. seal runs before retx storage so retransmits resend the sealed frame,
	// open before the reorder buffer. Set once at handshake, nil otherwise.
	seal func(seq uint32, plaintext []byte) []byte
	open func(seq uint32, ciphertext []byte) ([]byte, error)

	// FEC (fec.go, fec_mux.go), enabled when both advertise CapFEC. It works on sealed frames,
	// rebuilding from any K of K+R symbols. Inert when off.
	fecEnabled     bool
	fecStriper     *fecStriper
	fecReassembler *fecReassembler
	fecRepairMu    sync.Mutex
	fecRepairQ     []fecRepairFrame
	// Keep each leg to at most fecDefaultR frames of a K-frame block, so a stalled leg stays
	// recoverable. fecStripeUsed counts per leg for the current block.
	fecStripeMu    sync.Mutex
	fecStripeBlock uint32
	fecStripeUsed  map[int]int
	// FEC telemetry (atomic): repair bytes sent and received, and frames recovered.
	fecRepairBytesSent atomic.Uint64
	fecRepairBytesRecv atomic.Uint64
	fecReconstructs    atomic.Uint64

	// legs holds one record per leg, in the rg's legs order. legMu guards the
	// slice and each record's ready, standby and group. See muxLeg.
	legMu sync.RWMutex
	legs  []*muxLeg

	// ecfLastRebuildNano times the previous ECF refresh to get byte rates. Under legMu.
	ecfLastRebuildNano int64

	// standbyNewLegs puts new aux legs (never leg 0) in standby for a promoting rotation engine
	// to admit. Otherwise they are active on add. Guarded by legMu.
	standbyNewLegs bool
	// standbyFillsFloor exempts from standbyNewLegs a new leg the active set
	// needs to reach the adaptive floor. Initiator only. Guarded by legMu.
	standbyFillsFloor bool

	// legLatencyFn gives a leg's end-to-end latency in ms (0 = none, nil in tests). Read under
	// rg.mu, lock order rg.mu then legLivenessMu.
	legLatencyFn func(uuid.UUID) float64

	// confinedFwd* cache the confined forward leg and its challenger, so it does not oscillate.
	// Only used under the route group's mu.
	confinedFwdIdx      int
	confinedFwdLatMs    float64
	confinedFwdAtNano   int64
	confinedFwdChalIdx  int
	confinedFwdChalHits int

	// confinedFwdCur mirrors confinedFwdIdx for readers without rg.mu (waitSendWindow).
	// -1 means none.
	confinedFwdCur atomic.Int64

	// onForwardRehome is called under rg.mu when the forward leg changes. prev is -1 the first
	// time, when no event is emitted.
	onForwardRehome func(prev, next int, tp *transport.ManagedTransport, legs int, reason string)

	// onLegProbeRuling is called with legMu dropped when a leg becomes probe-only or is restored.
	onLegProbeRuling func(idx, legs int, tp *transport.ManagedTransport, probeOnly bool, reason string)

	// fwdFan latches forward fan-out, where siblings carry overflow while a sustained upload
	// fills the confined leg's window (unidir.go).
	fwdFan forwardFanout

	// onForwardFanout is called when that latch moves. It runs with or without locks held, so
	// it must take none.
	onForwardFanout func(on bool, idx int, reason string)
}

const (
	// confinedForwardRefresh limits how often the forward leg is re-measured, since latencies
	// change only at pong cadence and each read takes a lock.
	confinedForwardRefresh = 250 * time.Millisecond
	// A challenger must be this much faster for forwardSwitchSamples refreshes before the
	// forward leg moves, since each flip splits uploads. Live as ForwardSwitchMargin().
	forwardSwitchMarginDefault  = 0.2
	forwardSwitchSamplesDefault = 2
)

// reorderWindowDefault caps packets held for a gap (~2*sum(BW)*RTT_max). Legs are reliable,
// so never skip a gap. At the cap, drop excess. TODO adapt to measured RTT.
const reorderWindowDefault = 32768

// newRouteMux creates a new routeMux instance with all sub-components initialized.
func newRouteMux(logger *logging.Logger, sackEnabled bool) *routeMux {
	m := &routeMux{
		logger:      logger,
		knobHolder:  routersettings.NewHolder(""),
		reorderBuf:  newReorderBuffer(routersettings.ReorderWindow.Int()),
		tpSelector:  newTransportSelector(),
		sackEnabled: sackEnabled,
		sackTracker: newSACKTracker(),
		// Match the retx window to the reorder window so lost data is still held while the peer
		// waits on the gap.
		retxBuf:  newRetxBuffer(routersettings.ReorderWindow.Int()),
		windowCh: make(chan struct{}, 1),
		// Proactive HoL retransmit tracker is always constructed; it is only
		// consulted when holRetxEnabled is set at handshake (see hol_retx.go).
		holRetx: newHolRetxTracker(),
		// No leg held by the forward confinement yet, and no challenger.
		confinedFwdIdx:     -1,
		confinedFwdChalIdx: -1,
	}
	m.confinedFwdCur.Store(-1)
	// Set the baseline RACK factor here, since atomic.Int64 has noCopy and cannot go in a
	// struct literal.
	m.rackFactorMilli.Store(int64(routersettings.RackReorderFactor.Ratio() * 1000))
	// Feed send-to-ack delays to RACK, since under load queuing dominates and only this sees it.
	m.retxBuf.onAckDelay = m.recordAckDelay
	m.retxBuf.onAckDelayTp = m.recordAckDelayTp
	// Default to ECF, which spills to a slower leg only when the fastest is full, so the
	// reorder frontier does not stall. A routing policy can override it.
	m.tpSelector.SetMode(WeightModeECF)
	return m
}

// byteDelta is cur-prev, clamped at 0 so a counter reset (route rebuild) yields
// no negative rate.
func byteDelta(cur, prev uint64) uint64 {
	if cur >= prev {
		return cur - prev
	}
	return 0
}

// ewmaRate folds a byte delta over secs seconds into the running bytes/sec EWMA
// (goodputEWMAAlpha weights the newest sample). A zero prior seeds directly.
func ewmaRate(prev float64, delta uint64, secs float64) float64 {
	sample := float64(delta) / secs
	if prev == 0 {
		return sample
	}
	return goodputEWMAAlpha*sample + (1-goodputEWMAAlpha)*prev
}

// msSinceNano returns a UnixNano stamp's age in ms, or -1 if never set, which is a different
// diagnosis from 0.
func msSinceNano(p *atomic.Int64) float64 {
	nano := p.Load()
	if nano == 0 {
		return -1
	}
	return float64(time.Since(time.Unix(0, nano))) / float64(time.Millisecond)
}

// distributionMode returns the selector's current weight mode (how packets are
// spread across the legs). WeightModeAuto when the selector is absent.
func (m *routeMux) distributionMode() WeightMode {
	if m.tpSelector == nil {
		return WeightModeAuto
	}
	return m.tpSelector.Mode()
}

// RACK-TLP threshold bounds (after RFC 8985), derived from live per-leg RTTs so fast paths
// recover quickly and slow legs are not declared lost early.
const (
	rackReorderFactorDefault = 1.25                    // slow-leg RTT × this = the reordering tolerance
	rackFloorDefault         = 60 * time.Millisecond   // never retransmit sooner than this (anti-storm)
	rackCeilDefault          = 1500 * time.Millisecond // never wait longer than this
	rackDefaultNoRTTDefault  = 300 * time.Millisecond  // before any leg RTT is measured
)

// Per-leg send window (test plan §3.1). A window may double per refresh, and a writer
// parks at most sendWindowWaitMax before sending anyway.
const (
	ecfWindowMarginDefault       = 2.0
	ecfMinWindowBytesDefault     = 128 * 1024
	ecfMaxWindowBytesDefault     = 8 * 1024 * 1024
	sendWindowWaitMaxDefault     = 250 * time.Millisecond
	sendWindowPollDefault        = 20 * time.Millisecond
	windowRefreshIntervalDefault = 100 * time.Millisecond
)

// Outclassed-leg gate. Cut a leg only if its delay is legStarveRatio times the best and
// delivery under 1/ratio, never below legProbeMinBasisMs.
const (
	legStarveRatioDefault     = 6.0
	legProbeBytesDefault      = 64 * 1024
	legProbeMinBasisMsDefault = 250.0
	legProbeMinWindowDefault  = 250 * time.Millisecond
	legDelivAlphaDefault      = 0.3
)
