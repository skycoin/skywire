// Package router pkg/router/route_group.go c2-net-routing
package router

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/ioutil"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/util/deadline"
)

const (
	defaultRouteGroupKeepAliveInterval = DefaultRouteKeepAlive / 2
	defaultReadChBufSize               = 1024
	closeRoutineTimeout                = 2 * time.Second
	// intakeChBufSize is the depth of a group's intake queue (see serveIntake). It is not a
	// knob, since resizing live channels would need new locking.
	intakeChBufSize = 1024
	// intakeWarnInterval limits the queue-full warning per group, since per-packet warnings can
	// wedge a visor.
	intakeWarnInterval = 10 * time.Second
	// maxConsecutiveWriteFailures is the number of consecutive transport write failures
	// before the RouteGroup closes itself to stop spamming logs.
	maxConsecutiveWriteFailures = 5

	// legLivenessInterval is how often each leg is pinged end to end, which catches failures
	// past the first hop. Every visor already echoes pings.
	legLivenessIntervalDefault = 30 * time.Second
	// legPongMissThreshold is the missed probes before a leg is dropped. Its shared transport
	// stays open, and the last leg is never dropped.
	legPongMissThresholdDefault = 3
	// legDataProgressInterval is how often per-leg RecvBytes is sampled, to catch a leg that
	// loses bulk data but still answers pings.
	legDataProgressIntervalDefault = 5 * time.Second
	// legDataStallGapAge is how long a gap must stay open before the stalled-leg prune acts.
	// It is long enough to ignore latency skew.
	legDataStallGapAgeDefault = 3 * time.Second
	// legBlackHoleMinTopBytes is what the best leg must move per interval before a leg under
	// 1/64 of it is pruned as a black hole, even with no stall.
	legBlackHoleMinTopBytesDefault = 128 * 1024
	// soleBlackHole* reap a sole leg that sent over soleBlackHoleSentFloor but delivered no
	// payload for soleBlackHoleTicks. Counters are cumulative.
	soleBlackHoleSentFloorDefault = 256
	soleBlackHoleTicksDefault     = 3
	// reorderStallInterval is how often to check for a gap past reorderTimeout and SACK it.
	// Keep it shorter than reorderTimeout.
	reorderStallIntervalDefault = 500 * time.Millisecond

	// legStateResyncInterval is how often the full active set is re-sent (CapLegState), so one
	// lost signal cannot desync the ends for good.
	legStateResyncIntervalDefault = 7 * time.Second

	// bandDemoteRatio demotes an active leg this far off median latency, on either side. It
	// matches the adaptive engine's outlier multiplier.
	bandDemoteRatioDefault = 3.0
	// bandAdmitRatio re-admits a standby leg within this factor of the median. It is tighter
	// than the demote ratio to stop flapping.
	bandAdmitRatioDefault = 2.5
	// bandDemoteRatioTight and bandAdmitRatioTight are the pair for capacity mode, where a wide
	// latency spread stalls the no-skip reorder frontier.
	bandDemoteRatioTightDefault = 2.0
	bandAdmitRatioTightDefault  = 1.6
	// goodputGateFrac spares a leg from latency demotion if it delivers this share of the best,
	// since its latency is then its own queuing.
	goodputGateFracDefault = 0.15
	// bandMinLegs is the measured legs needed before the latency band runs, so the median
	// means something.
	bandMinLegsDefault = 3
)

var (
	// ErrNoTransports is returned when RouteGroup has no transports.
	ErrNoTransports = errors.New("no transports")
	// ErrNoRules is returned when RouteGroup has no rules.
	ErrNoRules = errors.New("no rules")
	// ErrBadTransport is returned when transport is nil.
	ErrBadTransport = errors.New("bad transport")
	// ErrRuleTransportMismatch is returned when number of forward rules does not equal to number of transports.
	ErrRuleTransportMismatch = errors.New("rule/transport mismatch")
	// ErrNoSuitableTransport is returned when no suitable transport was found.
	ErrNoSuitableTransport = errors.New("no suitable transport")
	// ErrNoRouteFound is return when no route founds after specific tries
	ErrNoRouteFound = errors.New("no route founds")
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

type sendServicePacketFn func(interval time.Duration)

// RouteGroupConfig configures RouteGroup.
type RouteGroupConfig struct {
	ReadChBufSize     int
	KeepAliveInterval time.Duration
	// FEC advertises CapFEC in the mux handshake so repair frames are striped
	// alongside data. Off by default (router Config.MuxFEC).
	FEC bool
}

// DefaultRouteGroupConfig returns default RouteGroup config.
// Used by default if config is nil.
func DefaultRouteGroupConfig() *RouteGroupConfig {
	return &RouteGroupConfig{
		KeepAliveInterval: defaultRouteGroupKeepAliveInterval,
		ReadChBufSize:     defaultReadChBufSize,
	}
}

// groupLeg is one leg of a route group, a transport with its forward and consume rules.
// See docs/design/mux-leg-model.md.
type groupLeg struct {
	tp  *transport.ManagedTransport
	fwd routing.Rule
	rvs routing.Rule // nil on a forward-only leg
	// hops is the leg's full forward route, nil until recordLegRoute has it.
	hops []routing.Hop
	// remoteTp is the far end's first-hop transport for this leg, the reverse
	// path's first hop. uuid.Nil when the leg was recorded without one.
	remoteTp uuid.UUID
}

// legTransports copies the transports out of legs. It allocates, so it is for
// snapshots taken off the per-packet path.
func legTransports(legs []groupLeg) []*transport.ManagedTransport {
	tps := make([]*transport.ManagedTransport, len(legs))
	for i := range legs {
		tps[i] = legs[i].tp
	}
	return tps
}

type RouteGroup struct {
	lastSent atomic.Int64

	// lastRecv is the last inbound packet time, so a downloading group is not read as idle by
	// the service gate (service_gate.go).
	lastRecv atomic.Int64

	// consecutiveWriteFailures tracks repeated transport write errors.
	// After maxConsecutiveWriteFailures, the RouteGroup closes itself.
	consecutiveWriteFailures atomic.Int32

	// wake releases the service loops parked by their gate (service_gate.go).
	wake serviceWake

	mu sync.Mutex

	cfg    *RouteGroupConfig
	logger *logging.Logger
	desc   routing.RouteDescriptor // describes the route group
	rt     routing.Table
	// appName is the dialing app, empty on the accept side. Mux info looks groups up by it,
	// since the SrcPort is ephemeral.
	appName string
	// knobHolder holds this group's router knobs, the visor catalog plus the app's overrides
	// (settings_group.go).
	knobHolder *routersettings.Holder
	// tunnelRole is the dialing app's label, "active" or "standby". It is empty on the accept
	// side and for groups that are not tunnels.
	tunnelRole string
	// promoteWiring wires the policy tick and self-heal of a tunnel dialed
	// as a pooled standby, run once when the shape promotes it to active.
	promoteWiring func()
	// legReserve marks a group built by a leg split. It may be taken as a leg but never
	// promoted to a tunnel. Set before registration and never changed.
	legReserve bool

	handshakeProcessed chan struct{}
	// earlyData is the data held until the handshake. Intake worker only.
	earlyData              []routing.Packet
	handshakeProcessedOnce sync.Once
	encrypt                bool

	// Per-frame noise state, guarded by rg.mu. perFrameNoiseMsg is cached so a handshake
	// retransmit does not advance the noise state again.
	perFrameNoiseWant   bool
	nsConf              noise.Config
	ns                  *noise.Noise
	perFrameNoiseMsg    []byte
	perFrameNoiseActive bool
	perFrameNoiseOnce   sync.Once

	// forwardHops stores the complete route path as originally calculated.
	// This is the full multi-hop route, not just local transports.
	forwardHops []routing.Hop

	// initiator is true if this visor dialed the remote end. It is never changed after
	// construction.
	initiator bool

	// localPK is this visor's key, since both ends see themselves as the descriptor's Dst. It
	// is null without a noise config.
	localPK cipher.PubKey

	// legs holds one entry per leg, index 0 the primary. Guarded by mu.
	legs []groupLeg
	// rvsOnly holds consume rules that pair with no leg. Guarded by mu.
	rvsOnly []routing.Rule

	// readCh holds incoming packets the Router reads with ReadPacket and pushes here.
	readCh  chan []byte  // push reads from Router
	readBuf bytes.Buffer // for read overflow

	// inCh is the inbound queue, so a stuck group cannot block the router's one read loop.
	// One worker keeps packet order. Close packets bypass it.
	inCh chan routing.Packet
	// intakeDrops counts drops on a full inCh, and intakeWarnAt rate-limits the warning.
	intakeDrops  atomic.Uint64
	intakeWarnAt atomic.Int64

	readDeadline  deadline.PipeDeadline
	writeDeadline deadline.PipeDeadline

	networkStats *networkStats

	// createdAt and closeObserver let the router learn of routes that died young with no data
	// (dead_route_cache.go). Both are written once at setup.
	createdAt       time.Time
	closeObserverMu sync.Mutex
	closeObserver   func(age time.Duration, carried uint64)

	// used as a bool to indicate if this particular route group initiated close loop
	closeInitiated   atomic.Int32
	remoteClosedOnce sync.Once
	remoteClosed     chan struct{}
	closed           chan struct{}
	closeHold        closeHold
	// closeEarly is the closes that came before the group was set up, guarded by router.mx.
	closeEarly []routing.Packet
	// intakeDone closes when the intake worker has delivered what came before the close.
	intakeDone chan struct{}
	// rotateNow runs on_tick at once after a leg death. It is buffered and sent non-blocking,
	// so repeats coalesce.
	rotateNow chan struct{}
	// closeDonePending counts outstanding close acks. A counter and channel avoid WaitGroup
	// reuse panics.
	closeDonePending atomic.Int32 // atomic counter of outstanding close acks
	// closeDoneCh closes when closeDonePending reaches 0. Three goroutines reach it, so use
	// only closeDone() and signalCloseDone().
	closeDoneMu   sync.Mutex
	closeDoneOnce sync.Once
	closeDoneCh   chan struct{}
	once          sync.Once // guards the readCh/remoteClosed cleanup
	closedOnce    sync.Once // guards close(rg.closed) — closable from two paths

	errorMu    sync.RWMutex
	closeError error

	// For synchronous latency measurement
	pendingPongCh chan float64 // Receives measured latency when pong arrives
	pendingPongMu sync.Mutex

	// Route multiplexing layer (nil when mux not negotiated).
	// Encapsulates sequencing, reordering, SACK, and transport selection.
	mux *routeMux

	// rehomeHost is the router, needed to resolve another group for a leg re-home. Nil outside
	// a router, which refuses every re-home (leg_rehome.go).
	rehomeHost legRehomeHost

	// legChangeHook fires when legs change, and a non-Unset DistributionConfig is re-applied.
	// See LegChangeHook in dial_hook.go.
	legChangeHook LegChangeHook
	// legChangeInfo is the DialInfo given to the hook. It is unset on accept-side groups.
	legChangeInfo DialInfo

	// rotationHook fires every rotationInterval and its RotationAction is applied. A zero
	// interval starts no goroutine (dial_hook.go).
	rotationHook     RotationHook
	rotationApplyAdd func(excludeHops []string)
	// rotationApplyAddForward dials a forward-only aux leg, leaving downloads untouched.
	// Nil disables forward widening.
	rotationApplyAddForward func(excludeHops []string)
	rotationInterval        time.Duration

	// standbyNewLegs makes new aux legs start in warm standby, so rotation promotes them one at
	// a time. Set when SetRotation wires a promoting engine.
	standbyNewLegs bool

	// selfHealAdd dials replacements for dead legs up to selfHealTarget without blocking
	// traffic. healInFlight stops overlapping heals.
	selfHealAdd    func(excludeHops []string)
	selfHealTarget int
	healInFlight   atomic.Bool
	// poolStandbys is how many standby tunnels this group's session held at
	// the arbiter's last tick. See poolOwnsRefill.
	poolStandbys atomic.Int32

	// The pool arbiter's state for this group (pool_arbiter.go), guarded by rg.mu.
	poolTaken     []poolTakenLeg
	poolLastTake  time.Time
	poolLoadAt    time.Time
	poolBusySince time.Time
	poolBytesMark uint64
	// poolBytesAt is when poolBytesMark was sampled, so the episode is judged
	// on a RATE rather than on "any delta at all" (see poolLoadSignal).
	poolBytesAt time.Time

	// dirFanoutTicks throttles the directional confinement/fan-out summary logged
	// by legDataProgressServiceFn (see there) so a busy download does not spam it.
	dirFanoutTicks int

	// dirMisplacedTicks counts consecutive samples in which the download arrived
	// on legs this end did not select for it (see downloadMisplacedBytes).
	dirMisplacedTicks int

	// Per-leg liveness state keyed by transport ID, so it survives index shifts. Never hold
	// legLivenessMu while taking rg.mu.
	legLivenessMu sync.Mutex
	legPongSeen   map[uuid.UUID]bool

	// reorderWedge* throttle stall warnings. Only the stall goroutine writes them, and MuxStats
	// reads the exposed counters, so those are atomic.
	soleBHTicks           int
	reorderWedgeTicks     atomic.Int64
	reorderWedgeStartNano atomic.Int64
	reorderWedgeSeq       atomic.Uint32
	reorderWedges         atomic.Uint64
	reorderWedgeLongestMs atomic.Int64
	reorderWedgeLoggedAt  time.Duration

	// delayedAckArmed guards the one-shot delayed-ack timer (see
	// scheduleDelayedAck): 1 while a timer is outstanding. Atomic.
	delayedAckArmed atomic.Int32
	legMissed       map[uuid.UUID]int
	inflightPings   map[int64]uuid.UUID
	// legE2ELatency is the smoothed end-to-end RTT per leg, unlike tp.GetLatency() which is the
	// first hop only. Guarded by legLivenessMu.
	legE2ELatency map[uuid.UUID]float64
	// legOWD holds raw RTT samples per leg for RFC 8382 shared-bottleneck detection
	// (bottleneck.go). Guarded by legLivenessMu.
	legOWD map[uuid.UUID]*sbdWindow
	// legRTTWin holds a time window of raw RTTs per leg. The band uses the minimum, which load
	// does not inflate. Guarded by legLivenessMu.
	legRTTWin map[uuid.UUID]*legRTTWindow
	// sbdTrialMu guards sbdTrials, sbdIndependent and sbdRuledAt. Leaf lock: NEVER
	// held while taking rg.mu, legLivenessMu or adaptiveParkMu.
	sbdTrialMu sync.Mutex
	// sbdTrials holds provisional shared-bottleneck parks, judged by group goodput with the leg
	// out (sbd_trial.go).
	sbdTrials map[uuid.UUID]sbdTrial
	// sbdAckedPrev is each leg's SACKed byte count at the last tick, for send rate deltas.
	// Guarded by sbdTrialMu.
	sbdAckedPrev map[uuid.UUID]uint64
	// sbdIndependent holds, per leg PAIR, the verified-independent window a failed
	// park trial opened: while it runs, no SBD ruling may merge those two legs.
	sbdIndependent map[sbdPairKey]sbdSuppression
	// sbdRuledAt is when each leg pair last got an observe-only ruling, to avoid an event every
	// tick. Guarded by sbdTrialMu.
	sbdRuledAt map[sbdPairKey]time.Time
	// adaptiveParkMu guards adaptiveParks. Leaf lock: NEVER held while taking
	// rg.mu or legLivenessMu.
	adaptiveParkMu sync.Mutex
	// adaptiveParks records who parked each leg and why, so two controllers do not trade it
	// back and forth (park_hysteresis.go).
	adaptiveParks map[uuid.UUID]adaptivePark
	// peerParkMu guards peerParkedLegs. Leaf lock: NEVER held while taking rg.mu.
	peerParkMu sync.Mutex
	// peerParkedLegs are legs standby because the peer said so. The resync must not re-assert
	// them, or both ends pin the leg down.
	peerParkedLegs map[uuid.UUID]struct{}
	// legRecvSnap is each leg's last RecvBytes, for the data-progress prune of legs that lose
	// data but still answer pings. Guarded by legLivenessMu.
	legRecvSnap map[uuid.UUID]uint64
	// closeReason is a more precise reason for the next close (setCloseReason). It has its own
	// mutex, as closes happen with and without rg.mu.
	closeReasonMu sync.Mutex
	closeReason   string
	// muxEvents is the router's shared history of leg and group changes (mux_events.go). Nil
	// records nothing.
	muxEvents *muxEventRing
	// ownEvents is this group's own event ring (mux.event_ring_per_group), so a busy group
	// cannot evict its history.
	ownEvents muxEventRing
}

// NewRouteGroup creates a new RouteGroup.
func NewRouteGroup(cfg *RouteGroupConfig, rt routing.Table, desc routing.RouteDescriptor, mLoggger *logging.MasterLogger) *RouteGroup {
	if cfg == nil {
		cfg = DefaultRouteGroupConfig()
	}
	logger := logging.MustGetLogger(fmt.Sprintf("RouteGroup %s", desc.String()))
	if mLoggger != nil {
		logger = mLoggger.PackageLogger(fmt.Sprintf("RouteGroup %s", desc.String()))
	}

	rg := &RouteGroup{
		cfg:                cfg,
		logger:             logger,
		desc:               desc,
		rt:                 rt,
		legs:               make([]groupLeg, 0),
		readCh:             make(chan []byte, cfg.ReadChBufSize),
		inCh:               make(chan routing.Packet, intakeChBufSize),
		readBuf:            bytes.Buffer{},
		remoteClosed:       make(chan struct{}),
		closed:             make(chan struct{}),
		intakeDone:         make(chan struct{}),
		rotateNow:          make(chan struct{}, 1),
		readDeadline:       deadline.MakePipeDeadline(),
		writeDeadline:      deadline.MakePipeDeadline(),
		handshakeProcessed: make(chan struct{}),
		networkStats:       newNetworkStats(),
		createdAt:          time.Now(),
		legPongSeen:        make(map[uuid.UUID]bool),
		legMissed:          make(map[uuid.UUID]int),
		inflightPings:      make(map[int64]uuid.UUID),
		legE2ELatency:      make(map[uuid.UUID]float64),
		legOWD:             make(map[uuid.UUID]*sbdWindow),
		legRTTWin:          make(map[uuid.UUID]*legRTTWindow),
		legRecvSnap:        make(map[uuid.UUID]uint64),
		sbdTrials:          make(map[uuid.UUID]sbdTrial),
		sbdIndependent:     make(map[sbdPairKey]sbdSuppression),
		sbdRuledAt:         make(map[sbdPairKey]time.Time),
		// Knobs start on the visor-wide view; setKnobApp re-resolves against the
		// owning app's overrides the moment the dial tag arrives.
		knobHolder: routersettings.NewHolder(""),
		ownEvents:  muxEventRing{perGroup: true},
	}

	// Start the intake worker now, since only it can close handshakeProcessed. Every abandoned
	// path calls Close(), so it cannot leak.
	go rg.serveIntake()

	return rg
}

// SetAppName records the app name on the group and its logger. An empty name is a no-op.
func (rg *RouteGroup) SetAppName(name string) {
	if name == "" {
		return
	}
	rg.appName = name
	rg.setKnobApp(name)
	rg.logger = &logging.Logger{FieldLogger: rg.logger.WithField("app_name", name)}
}

// AppName returns the rg's stored app name (set via SetAppName).
// Empty when the rg was created without app context (accept-side).
func (rg *RouteGroup) AppName() string {
	return rg.appName
}

// SetTunnelRole records "active" or "standby", and ignores an empty role. rg.mu guards it
// because MuxStats reads it.
func (rg *RouteGroup) SetTunnelRole(role string) {
	if role == "" {
		return
	}
	// This app labels tunnels, so an unlabeled group of it is one whose role has not arrived
	// (pool_arbiter.go).
	noteRoleReportingApp(rg.AppName())
	rg.mu.Lock()
	prev := rg.tunnelRole
	rg.tunnelRole = role
	var wire func()
	if role == tunnelRoleActive {
		wire, rg.promoteWiring = rg.promoteWiring, nil
	}
	rg.mu.Unlock()
	// PROMOTION of a pooled tunnel: it now carries streams, so the routing
	// policy governs it like a tunnel born active.
	if wire != nil {
		wire()
	}
	// On demotion to standby, give back the extra legs now (pool_arbiter.go).
	if role == tunnelRoleStandby && prev != tunnelRoleStandby {
		rg.shedLegsForStandby()
	}
}

// setPromoteWiring keeps the policy wiring of a tunnel dialed as a pooled
// standby until SetTunnelRole promotes it. A tunnel already active is wired now.
func (rg *RouteGroup) setPromoteWiring(wire func()) {
	rg.mu.Lock()
	active := rg.tunnelRole == tunnelRoleActive
	if !active {
		rg.promoteWiring = wire
	}
	rg.mu.Unlock()
	if active {
		wire()
	}
}

// TunnelRole returns the dialing app's label for this route group ("active" /
// "standby"), or "" when it has none.
func (rg *RouteGroup) TunnelRole() string {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return rg.tunnelRole
}

// Read returns the next packet payload, which the Router pushes to readCh.
func (rg *RouteGroup) Read(p []byte) (n int, err error) {
	if rg.isClosed() {
		return 0, io.ErrClosedPipe
	}

	if rg.readDeadline.Closed() {
		return 0, timeoutError{}
	}

	if len(p) == 0 {
		return 0, nil
	}

	return rg.read(p)
}

// Write splits the payload into frames of at most maxWritePayload bytes, each with its own
// leg selection. An oversize frame would leave a sequence hole at the peer.
func (rg *RouteGroup) Write(p []byte) (n int, err error) {
	if rg.isClosed() {
		return 0, io.ErrClosedPipe
	}

	if rg.writeDeadline.Closed() {
		return 0, timeoutError{}
	}

	if len(p) == 0 {
		return 0, nil
	}

	// Wake the service loops before the send-window wait, so the window is being refreshed.
	rg.signalServiceWake()

	for n < len(p) {
		// Wait while every ready leg is at its send window, so a slow leg is not overfilled. The
		// wait is bounded.
		if rg.mux != nil {
			rg.mu.Lock()
			legsSnap := append([]groupLeg(nil), rg.legs...)
			rg.mu.Unlock()
			rg.mux.waitSendWindow(legsSnap, rg.closed)
		}
		rg.mu.Lock()
		chunk := len(p) - n
		if maxChunk := rg.maxWritePayload(); chunk > maxChunk {
			chunk = maxChunk
		}
		tp, rule, leg, err := rg.nextTransport(p[n : n+chunk])
		rg.mu.Unlock()
		if err != nil {
			return n, err
		}

		written, err := rg.write(p[n:n+chunk], tp, rule, leg)
		n += written
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// maxWritePayload is the uint16 packet limit less mux overhead. Call it with rg.mu held.
func (rg *RouteGroup) maxWritePayload() int {
	if rg.mux == nil {
		return math.MaxUint16
	}
	return math.MaxUint16 - rg.mux.frameOverhead()
}

// Close closes a RouteGroup.
func (rg *RouteGroup) Close() error {
	if rg.isClosed() {
		return io.ErrClosedPipe
	}

	rg.closeHoldEnd()

	if rg.isRemoteClosed() {
		// Remote is closed, so only signal. closedOnce stops concurrent Close() calls from closing
		// the channel twice.
		rg.closedOnce.Do(func() { close(rg.closed) })
		return nil
	}

	rg.closeInitiated.Store(1)

	// Do not hold rg.mu here. close() waits for peer replies, and the single packet loop would
	// block on the lock and stall the whole visor (#4217).
	return rg.close(routing.CloseRequested)
}

// LocalAddr returns destination address of underlying RouteDescriptor.
func (rg *RouteGroup) LocalAddr() net.Addr {
	return rg.desc.Dst()
}

// RemoteAddr returns source address of underlying RouteDescriptor.
func (rg *RouteGroup) RemoteAddr() net.Addr {
	return rg.desc.Src()
}

// SetDeadline sets both read and write deadlines.
func (rg *RouteGroup) SetDeadline(t time.Time) error {
	if err := rg.SetReadDeadline(t); err != nil {
		return err
	}

	return rg.SetWriteDeadline(t)
}

// SetReadDeadline sets read deadline.
func (rg *RouteGroup) SetReadDeadline(t time.Time) error {
	rg.readDeadline.Set(t)
	return nil
}

// SetWriteDeadline sets write deadline.
func (rg *RouteGroup) SetWriteDeadline(t time.Time) error {
	rg.writeDeadline.Set(t)
	return nil
}

// Alive checks whether connection is alive.
func (rg *RouteGroup) Alive() bool {
	return !rg.isClosed() && !rg.isRemoteClosed()
}

// Latency returns latency till remote (ms).
func (rg *RouteGroup) Latency() time.Duration {
	return rg.networkStats.Latency()
}

// UploadSpeed returns upload speed (bytes/s).
func (rg *RouteGroup) UploadSpeed() uint32 {
	return rg.networkStats.UploadSpeed()
}

// DownloadSpeed returns download speed (bytes/s).
func (rg *RouteGroup) DownloadSpeed() uint32 {
	return rg.networkStats.DownloadSpeed()
}

// BandwidthSent returns amount of bandwidth sent (bytes).
func (rg *RouteGroup) BandwidthSent() uint64 {
	return rg.networkStats.BandwidthSent()
}

// BandwidthReceived returns amount of bandwidth received (bytes).
func (rg *RouteGroup) BandwidthReceived() uint64 {
	return rg.networkStats.BandwidthReceived()
}

// SetError sets the close error.
func (rg *RouteGroup) SetError(err error) {
	rg.errorMu.Lock()
	defer rg.errorMu.Unlock()

	rg.closeError = err
}

// GetError gets the close error.
func (rg *RouteGroup) GetError() error {
	rg.errorMu.RLock()
	defer rg.errorMu.RUnlock()

	return rg.closeError
}

// read reads incoming data. It tries to fetch the data from the internal buffer.
// If buffer is empty it blocks on receiving from the data channel
func (rg *RouteGroup) read(p []byte) (int, error) {
	// first try the buffer for any already received data
	rg.mu.Lock()
	if rg.readBuf.Len() > 0 {
		n, err := rg.readBuf.Read(p)
		rg.mu.Unlock()

		return n, err
	}
	rg.mu.Unlock()

	// Return buffered data before reporting a remote close, since select picks ready cases at
	// random.
	select {
	case data, ok := <-rg.readCh:
		return rg.readData(data, ok, p)
	default:
	}

	select {
	case <-rg.readDeadline.Wait():
		return 0, timeoutError{}
	case <-rg.closed:
		return 0, io.ErrClosedPipe
	case <-rg.intakeDone:
		// readCh is never closed, so check once more for data that lost the race with the close.
		select {
		case data, ok := <-rg.readCh:
			return rg.readData(data, ok, p)
		default:
			return 0, io.EOF
		}
	case data, ok := <-rg.readCh:
		return rg.readData(data, ok, p)
	}
}

// readData buffers one delivery from readCh into p.
func (rg *RouteGroup) readData(data []byte, ok bool, p []byte) (int, error) {
	if !ok || len(data) == 0 {
		// Closed or empty data returns EOF, like the unix read() syscall.
		return 0, io.EOF
	}

	rg.mu.Lock()
	defer rg.mu.Unlock()

	return ioutil.BufRead(&rg.readBuf, data, p)
}

// write sends data on tp. leg is the mux record of the leg tp belongs to, taken
// under rg.mu with the pick, and nil when the group has no mux.
func (rg *RouteGroup) write(data []byte, tp *transport.ManagedTransport, rule routing.Rule, leg *muxLeg) (int, error) {
	var packet routing.Packet
	var seq uint32
	var err error
	if rg.mux != nil {
		// Tag the retx entry with the transport's stable UUID (leg indices
		// shift on slice compaction, so an index tag goes stale mid-session).
		tpID := uuid.Nil
		if tp != nil {
			tpID = tp.Entry.ID
		}
		packet, seq, err = rg.mux.wrapPayload(rule.NextRouteID(), data, tpID)
	} else {
		packet, err = routing.MakeDataPacket(rule.NextRouteID(), data)
	}
	if err != nil {
		return 0, err
	}

	rg.logger.WithField("func", "RouteGroup.write").Tracef("Writing packet of type %s, route ID %d and next ID %d", packet.Type(),
		rule.KeyRouteID(), rule.NextRouteID())

	if rg.writeDeadline.Unset() {
		// Nothing could end the wait early, so write on this goroutine.
		err = rg.writePacket(context.Background(), tp, packet, rule.KeyRouteID())
	} else {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		select {
		case <-rg.writeDeadline.Wait():
			return 0, timeoutError{}
		case err = <-rg.writePacketAsync(ctx, tp, packet, rule.KeyRouteID()):
		}
	}
	if err != nil {
		if rg.resendOnAnotherLeg(tp, seq) {
			return len(data), nil
		}
		return 0, err
	}

	rg.lastSent.Store(time.Now().UnixNano())

	// Credit the leg that carried the packet. writePacket has already updated
	// the group's aggregate networkStats.
	leg.recordSent(uint64(packet.Size()))

	// FEC: if wrapPayload just completed a block, schedule its repair frames
	// on the fastest live leg (off the data path). Inert unless CapFEC negotiated.
	if rg.mux != nil && rg.mux.fecEnabled && rg.mux.fecRepairsPending() {
		go rg.flushFECRepairs()
	}

	return len(data), nil
}

// flushFECRepairs sends queued FEC repair frames on the fastest live leg, best effort, in
// its own goroutine.
func (rg *RouteGroup) flushFECRepairs() {
	if rg.mux == nil || !rg.mux.fecEnabled {
		return
	}
	frames := rg.mux.fecDrainRepairs()
	if len(frames) == 0 {
		return
	}
	rg.mu.Lock()
	tp, rule, _, err := rg.mux.selectFastestTransport(rg.legs)
	rg.mu.Unlock()
	if err != nil || tp == nil || rule == nil {
		return
	}
	for _, f := range frames {
		pkt, perr := routing.MakeRepairPacket(rule.NextRouteID(), f.blockID, f.idx, f.symLen, f.symbol)
		if perr != nil {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		rg.mux.fecRepairBytesSent.Add(uint64(pkt.Size()))
		errCh := rg.writePacketAsync(ctx, tp, pkt, rule.KeyRouteID())
		select {
		case <-rg.writeDeadline.Wait():
		case <-errCh: //nolint:errcheck
		}
		cancel()
	}
}

// writePaddingFrame emits one empty sequenced data frame (a FEC padding frame)
// through the normal mux send path, bypassing Write's empty-payload short-circuit.
func (rg *RouteGroup) writePaddingFrame() error {
	if rg.isClosed() || rg.writeDeadline.Closed() {
		return io.ErrClosedPipe
	}
	var empty []byte
	rg.mu.Lock()
	tp, rule, leg, err := rg.nextTransport(empty)
	rg.mu.Unlock()
	if err != nil {
		return err
	}
	_, err = rg.write(empty, tp, rule, leg)
	return err
}

// resendOnAnotherLeg resends a frame whose leg failed, so the write does not fail. It
// ignores directional confinement, as that leg may be the failed one.
func (rg *RouteGroup) resendOnAnotherLeg(failed *transport.ManagedTransport, seq uint32) bool {
	if rg.mux == nil || !rg.mux.sackEnabled || failed == nil || rg.isClosed() {
		return false
	}
	data := rg.mux.getRetxPayload(seq)
	if data == nil {
		return false
	}
	rg.mu.Lock()
	if len(rg.legs) == 0 || rg.legs[0].fwd == nil {
		rg.mu.Unlock()
		return false
	}
	tp, rule, idx, err := rg.mux.selectRetxTransport(rg.legs, failed.Entry.ID)
	leg := rg.mux.legAt(idx)
	rg.mu.Unlock()
	if err != nil || tp == nil || tp == failed {
		return false
	}
	packet, err := routing.MakeSequencedDataPacket(rule.NextRouteID(), seq, data)
	if err != nil {
		return false
	}
	if err := rg.writePacket(context.Background(), tp, packet, rule.KeyRouteID()); err != nil {
		return false
	}
	rg.mux.retxSetTp(seq, tp.Entry.ID)
	rg.lastSent.Store(time.Now().UnixNano())
	leg.recordSent(uint64(packet.Size()))
	leg.recordRetransmit()
	rg.logger.WithField("failed_tp", failed.Entry.ID).WithField("tp", tp.Entry.ID).
		Debugf("Leg write failed; sent seq %d on another leg", seq)
	return true
}

func (rg *RouteGroup) writePacketAsync(ctx context.Context, tp *transport.ManagedTransport, packet routing.Packet,
	ruleID routing.RouteID) chan error {
	errCh := make(chan error)
	go func() {
		defer close(errCh)
		err := rg.writePacket(ctx, tp, packet, ruleID)
		select {
		case <-ctx.Done():
			return
		case errCh <- err:
			return
		}
	}()

	return errCh
}

func (rg *RouteGroup) writePacket(ctx context.Context, tp *transport.ManagedTransport, packet routing.Packet,
	ruleID routing.RouteID) error {
	err := tp.WritePacket(ctx, packet)
	// note equality here. update activity only if there was NO error
	if err == nil {
		if packet.Type() != routing.ClosePacket && packet.Type() != routing.HandshakePacket {
			rg.networkStats.AddBandwidthSent(uint64(packet.Size()))
		}

		if err := rg.rt.UpdateActivity(ruleID); err != nil {
			if !rg.isClosed() {
				rg.logger.WithError(err).Debugf("error updating activity of rule %d", ruleID)
			}
		}
	}

	return err
}

// Initiator reports whether this visor dialed the remote end of the route
// (true) or accepted the route from a setup-node request (false).
func (rg *RouteGroup) Initiator() bool {
	return rg.initiator
}

// honorsMirrorActiveSet reports whether to follow the peer's active set (CapLegState), so
// the acceptor does not re-admit legs the initiator parked.
func (rg *RouteGroup) honorsMirrorActiveSet() bool {
	return rg.mux != nil && rg.mux.legStateEnabled && !rg.initiator
}

const (
	// legStallIgnore: the legs are IDLE, not stalled — leave them alone.
	legStallIgnore legStallAction = iota
	// legStallPark: park to warm standby (non-destructive, re-promotable).
	legStallPark
	// legStallRemove: remove + self-heal re-dial (a genuine data black-hole).
	legStallRemove
)
