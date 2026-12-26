// Package transport pkg/transport/managed_transport.go c2-net-transport
package transport

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	// logWriteInterval is how often the per-transport in-memory log
	// entry is flushed to the manager's LogStore. The log store is
	// in-memory (a simple map) so the flush is cheap, but at 460+
	// transports on a hub visor a 3-second per-transport tick
	// dominates runtime-scheduler CPU even when traffic is idle —
	// most ticks are no-ops because logMod() reports nothing changed.
	// 15s gives the same effective freshness for the survey/RPC
	// consumers that read these entries while cutting wakeup pressure
	// 5x.
	logWriteInterval = time.Second * 15
)

// Records number of managedTransports.
var mTpCount atomic.Int32

var (
	// ErrNotServing is the error returned when a transport is no longer served.
	ErrNotServing = errors.New("transport is no longer being served")
)

// ManagedTransportConfig is a configuration for managed transport.
type ManagedTransportConfig struct {
	client network.Client
	// ebc is the app-event broadcaster (*appevent.Broadcaster on native builds);
	// typed `any` to keep appevent (net/rpc) out of the TinyGo graph.
	ebc             any
	DC              DiscoveryClient
	LS              LogStore
	RemotePK        cipher.PubKey
	TransportLabel  Label
	InactiveTimeout time.Duration
	mlog            *logging.MasterLogger
	// QueueDeletion, when set, defers TPD deregistration to the manager's batch
	// deletion loop instead of making an HTTP call per transport close.
	QueueDeletion func(id uuid.UUID)
	// ConnReplaced is called before a new connection takes the place of one that
	// was in use. It must not block.
	ConnReplaced func(id uuid.UUID)
	// Initiator records whether this visor originated the transport (dialed
	// out) rather than accepting an inbound dial. Used only for reporting
	// (outgoing vs incoming counts); the transport itself is bidirectional.
	Initiator bool
}

// ManagedTransport manages a direct line of communication between two visor nodes.
// There is a single underlying transport between two edges.
// Initial dialing can be requested by either edge of the transport.
type ManagedTransport struct {
	log *logging.Logger

	rPK        cipher.PubKey
	Entry      Entry
	LogEntry   *LogEntry
	logMx      sync.Mutex
	logUpdates atomic.Uint32
	initiator  bool // we dialed out (outgoing) vs accepted an inbound dial (incoming)

	// openedAt and onClose feed the manager's transport event ring; see
	// transport_events.go.
	openedAt time.Time
	onClose  func(reason string)

	dc DiscoveryClient
	ls LogStore

	client      network.Client
	transport   network.Transport
	transportCh chan struct{}
	// push is set by Start when reads go to the push workers. Guarded by
	// transportMx.
	push        *pushState
	transportMx sync.Mutex
	// sendDig and recvDig hash each direction of the current conn, for the
	// checkpoints the peer's can be matched against (stream_digest.go).
	sendDig streamDigest
	recvDig streamDigest
	// writeSem serializes writers against each other on the underlying conn, so
	// a packet reaches the wire as one frame. It is deliberately NOT
	// transportMx: readPacket takes that one on every read, and holding it
	// across an underlying write serialized every read behind every write.
	// Never taken while transportMx is held.
	//
	// A channel rather than a sync.Mutex because the acquisition must be
	// CANCELLABLE: the holder can be parked on a wedged conn for its whole
	// write deadline, and a caller with a shorter deadline of its own (the
	// transit writer's forward.write_timeout) must be able to give up on the
	// queue instead of inheriting the holder's. Lazily made — &ManagedTransport{}
	// literals exist in tests — via writeSlot.
	semOnce  sync.Once
	writeSem chan struct{}

	// writeQ feeds writeLoop the writes whose caller may give up first.
	// writePending counts callers about to send on it.
	writeQOnce    sync.Once
	writeQ        chan writeReq
	writerRunning atomic.Bool
	writePending  atomic.Int32

	done         chan struct{}
	doneOnce     sync.Once
	wg           sync.WaitGroup
	connReplaced func(id uuid.UUID)

	timeout       time.Duration
	queueDeletion func(id uuid.UUID)

	latencyStats LatencyStats
	latencyMx    sync.RWMutex
	// latencySeq counts accepted latency samples. ProbeLatency watches it to
	// tell "the pong for MY ping landed" from "the record is still the stale one
	// I read a moment ago", without threading per-ping in-flight state through
	// handleTransportPong.
	latencySeq atomic.Uint64

	// Passive throughput estimate: the peak goodput this transport has been
	// OBSERVED to carry (real traffic, no active probe → zero overhead). Guarded
	// by throughputMx; last* hold the previous sample for the delta.
	throughputBps     float64
	throughputMx      sync.RWMutex
	lastBwSampleNanos int64
	lastBwSampleSent  uint64
	lastBwSampleRecv  uint64

	// Active packet-pair bandwidth probe (phase 2). bwProbeID is the last train
	// we sent; bwLastProbeNanos gates re-probing. The bwRecv* fields track the
	// train currently being RECEIVED (one at a time), guarded by bwRecvMx, to
	// compute receive-side inter-arrival dispersion.
	bwProbeID        atomic.Uint32
	bwLastProbeNanos atomic.Int64
	bwRecvMx         sync.Mutex
	bwRecvProbeID    uint32
	bwRecvFirstNanos int64
	bwRecvLastNanos  int64
	bwRecvCount      int

	// pingReadyAtNanos is the Unix-nanos timestamp captured on the
	// first tickPing call after the transport reaches the ready state
	// (mt.transport != nil). Zero means not-yet-ready. Used by
	// tickPing to schedule the one-time first ping and to gate the
	// fallback grace period without needing a per-transport timer
	// goroutine. atomic so the manager's central maintenance loop can
	// touch it lock-free.
	pingReadyAtNanos atomic.Int64

	// pongSeen is set true on the first transport pong ever received on
	// this transport, ARMING the half-open-link detector. Until a peer
	// has answered at least one ping we never close on missed pongs —
	// older visors that don't implement transport ping/pong would
	// otherwise be falsely reaped, severing working links to them.
	pongSeen atomic.Bool
	pinging  atomic.Bool // a maintenance ping is on its way
	// missedPongs counts pings sent with no intervening pong. Reset to 0
	// on every pong received and whenever the underlying transport is
	// (re)set. Once pongSeen is true and this reaches pongMissThreshold,
	// the far end has gone silent (a half-open link the OS hasn't torn
	// down) — the transport is closed + deregistered so it stops being
	// re-registered and routed through. This is what makes a dead edge's
	// transports actually expire from TPD instead of being kept alive by
	// the still-live edge's re-registration.
	missedPongs atomic.Int64

	// lastRecvNanos is the time (UnixNano) the readLoop last received ANY packet
	// (a pong, the peer's own ping, or route data). Stamped at Serve start and
	// updated on every read. It is the liveness signal for the UNARMED case the
	// pongSeen guard above skips: a live peer always sends its own 60s maintenance
	// pings (so we receive *something*), while a peer that has gone away — e.g. a
	// browser-visor tab that closed UNCLEANLY, leaving a half-open WS with no
	// FIN/RST — sends nothing. A transport that never armed AND has received
	// nothing for unarmedSilenceThreshold is a dead half-open link; close it.
	// Without this, such transports accumulated on a hub visor (the PWA host that
	// browser visors dial into) until the OS eventually tore the socket down —
	// hundreds of them, driving the scheduler/timer load.
	lastRecvNanos atomic.Int64

	// Used only by the readLoop goroutine in readPacket.
	readHdr        [routing.PacketHeaderSize]byte
	readDeadlineTp network.Transport
	readDeadlineAt time.Time

	// pingWriteFails counts consecutive transport-ping WRITES that
	// errored (e.g. i/o timeout to a peer that vanished). Reset to 0 on
	// any successful write and whenever the underlying transport is
	// (re)set. This closes the reaper gap the two counters above miss:
	// an ASYMMETRIC half-open link where the peer still sends us data
	// (so the readLoop's read deadline never fires and lastRecvNanos
	// stays fresh — unarmed-silence never triggers) but our writes to it
	// fail. Because our pings never reach the peer, it never pongs, so
	// pongSeen stays false and the missedPongs half-open detector never
	// arms either. Such a transport cannot carry a route (writes fail)
	// yet was never reaped — on a public hub these pile up in the
	// thousands and get re-published to TPD every cycle. Once writes
	// have failed pongMissThreshold consecutive ticks the link is closed.
	pingWriteFails atomic.Int64

	// malformedFrames counts received packets whose type byte is outside the
	// known range: the peer's framing is off (a size field that did not match
	// the bytes written). Logged with the header bytes; for `visor state`.
	malformedFrames atomic.Int64

	// cascadeHandler handles cascade protocol packets (route ID 0).
	// Set by the transport manager from the router's CascadeHandler.
	cascadeHandler func(p routing.Packet, mt *ManagedTransport)

	// dhtHandler handles DHT protocol packets (route ID 0).
	// Set by the transport manager from the DHT's TransportLayerDHT.
	dhtHandler func(p routing.Packet, mt *ManagedTransport)

	// setupRPCHandler handles RSN RPC relay packets (route ID 0).
	setupRPCHandler func(p routing.Packet, mt *ManagedTransport)

	// visorRPCHandler handles visor RPC packets (route ID 0).
	visorRPCHandler func(p routing.Packet, mt *ManagedTransport)
	// skynetFwdHandler handles skynet forward packets (route ID 0).
	skynetFwdHandler func(p routing.Packet, mt *ManagedTransport)
	// appDirectHandler handles direct skywire-network app dial packets
	// (route ID 0). The mux at the other end is what lets app clients
	// like skysocks-client / vpn-client reach app servers without going
	// through a route-setup-mediated route group.
	appDirectHandler func(p routing.Packet, mt *ManagedTransport)
}

// LatencyStats holds latency measurement statistics for a transport.
type LatencyStats struct {
	Min float64 `json:"min_ms"` // Minimum observed latency in milliseconds
	Max float64 `json:"max_ms"` // Maximum observed latency in milliseconds
	Avg float64 `json:"avg_ms"` // Average latency in milliseconds
}

// NewManagedTransport creates a new ManagedTransport.
func NewManagedTransport(conf ManagedTransportConfig) *ManagedTransport {
	aPK, bPK := conf.client.PK(), conf.RemotePK
	log := logging.MustGetLogger(fmt.Sprintf("tp:%s", conf.RemotePK.String()))
	if conf.mlog != nil {
		log = conf.mlog.PackageLogger(fmt.Sprintf("tp:%s", conf.RemotePK.String()))
	}
	entry := MakeEntry(aPK, bPK, conf.client.Type(), conf.TransportLabel)
	logEntry := MakeLogEntry(conf.LS, entry.ID, log)

	mt := &ManagedTransport{
		log:           log,
		rPK:           conf.RemotePK,
		dc:            conf.DC,
		ls:            conf.LS,
		client:        conf.client,
		Entry:         entry,
		LogEntry:      logEntry,
		transportCh:   make(chan struct{}, 1),
		done:          make(chan struct{}),
		timeout:       conf.InactiveTimeout,
		queueDeletion: conf.QueueDeletion,
		connReplaced:  conf.ConnReplaced,
		initiator:     conf.Initiator,
	}
	return mt
}

// Initiator reports whether this visor originated the transport (dialed
// out, "outgoing") rather than accepting an inbound dial ("incoming").
func (mt *ManagedTransport) Initiator() bool { return mt.initiator }

// GetLatency returns the average inter-visor ping latency in milliseconds.
// For backwards compatibility, returns the average latency.
func (mt *ManagedTransport) GetLatency() float64 {
	mt.latencyMx.RLock()
	defer mt.latencyMx.RUnlock()
	return mt.latencyStats.Avg
}

// GetLatencyStats returns the full latency statistics (min/max/avg).
func (mt *ManagedTransport) GetLatencyStats() LatencyStats {
	mt.latencyMx.RLock()
	defer mt.latencyMx.RUnlock()
	return mt.latencyStats
}

// MaxReasonableRTTMs is the upper bound for an accepted latency sample.
// handleTransportPong has no in-flight tracking, so a pong that finally
// arrives ~30s after its ping (delayed packet, suspended host, NIC
// queue stall) yields rttMs in the tens of seconds. Min/Avg shrug it
// off but Max only ever grows, so a single bad sample pins the
// transport's Max forever (or until the lat:<id> key TTLs out 35 days
// later). Real intercontinental RTT plus heavy queueing is comfortably
// under 5s; 30s is a generous floor for "obviously bogus".
//
// Exported so router-side latency producers (RouteGroup.MeasureLatency,
// RouteGroup.handlePongPacket) can apply the same threshold.
const MaxReasonableRTTMs = 30_000.0

// SetLatency sets the average inter-visor ping latency in milliseconds.
// For backwards compatibility; prefer SetLatencyStats for full statistics.
//
// Samples outside (0, MaxReasonableRTTMs] are dropped:
//   - rttMs <= 0 happens with ns-resolution timestamps on sub-µs loopback;
//     a 0 there clobbers Avg and (via the `latencyMs < Min` branch) Min.
//   - rttMs > MaxReasonableRTTMs happens when handleTransportPong receives
//     a long-delayed pong; that 30+ second value would pin Max indefinitely.
func (mt *ManagedTransport) SetLatency(latencyMs float64) {
	if latencyMs <= 0 || latencyMs > MaxReasonableRTTMs {
		return
	}
	mt.latencyMx.Lock()
	defer mt.latencyMx.Unlock()
	mt.latencyStats.Avg = latencyMs
	if mt.latencyStats.Min == 0 || latencyMs < mt.latencyStats.Min {
		mt.latencyStats.Min = latencyMs
	}
	if latencyMs > mt.latencyStats.Max {
		mt.latencyStats.Max = latencyMs
	}
	mt.latencySeq.Add(1)
}

// probeLatencyPoll is how often ProbeLatency re-reads the latency record while
// waiting for its pong. Short enough that a LAN RTT is not rounded up into tens
// of milliseconds of apparent latency, long enough to cost nothing.
const probeLatencyPoll = 5 * time.Millisecond

// ProbeLatency actively measures this transport's RTT: it sends one
// transport-level ping and waits for the pong to land, bounded by ctx. It
// returns the milliseconds the new sample recorded.
//
// Why it exists: the periodic ping (transportPingInterval) only samples a
// transport that is READY, so a transport this visor holds but has never carried
// traffic over can sit with no measurement at all — which is exactly the state a
// multi-tunnel dial finds its candidate first hops in when it must choose one
// (measured 2026-09-17: every candidate intermediate reported "unmeasured" at
// dial time and the ranking had nothing to rank on). One round trip on demand
// fills that gap.
//
// It returns the transport's existing sample immediately when it already has
// one, so callers can probe a whole candidate set unconditionally. The error
// path is "no measurement obtained" — ctx expired, or the transport is not
// serving; callers treat that exactly as unmeasured, never as a dial failure.
func (mt *ManagedTransport) ProbeLatency(ctx context.Context) (float64, error) {
	if ms := mt.GetLatency(); ms > 0 {
		return ms, nil
	}
	if mt.getTransport() == nil {
		return 0, errors.New("transport not serving")
	}
	before := mt.latencySeq.Load()
	mt.sendTransportPing()

	ticker := time.NewTicker(probeLatencyPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// One last read: the pong may have landed between the final tick
			// and the deadline.
			if ms := mt.GetLatency(); ms > 0 && mt.latencySeq.Load() != before {
				return ms, nil
			}
			return 0, ctx.Err()
		case <-mt.done:
			return 0, errors.New("transport closed")
		case <-ticker.C:
			if mt.latencySeq.Load() != before {
				if ms := mt.GetLatency(); ms > 0 {
					return ms, nil
				}
			}
		}
	}
}

// SetLatencyStats sets the full latency statistics. A snapshot with any
// field outside (0, MaxReasonableRTTMs] is rejected wholesale: a partial
// measurement (e.g. all five pings timed out except one that returned in
// <1µs) would otherwise overwrite a previously good record with a zero
// in min, and a stragglerpong on the upper end would pin Max forever.
func (mt *ManagedTransport) SetLatencyStats(stats LatencyStats) {
	if stats.Min <= 0 || stats.Max <= 0 || stats.Avg <= 0 {
		return
	}
	if stats.Min > MaxReasonableRTTMs || stats.Max > MaxReasonableRTTMs || stats.Avg > MaxReasonableRTTMs {
		return
	}
	mt.latencyMx.Lock()
	defer mt.latencyMx.Unlock()
	mt.latencyStats = stats
	mt.latencySeq.Add(1)
}

// GetBandwidth returns the current cumulative bandwidth for this transport.
func (mt *ManagedTransport) GetBandwidth() *BandwidthData {
	mt.logMx.Lock()
	defer mt.logMx.Unlock()

	return &BandwidthData{
		SentBytes: atomic.LoadUint64(mt.LogEntry.SentBytes),
		RecvBytes: atomic.LoadUint64(mt.LogEntry.RecvBytes),
	}
}

// sampleThroughput folds the goodput achieved SINCE THE LAST SAMPLE into a
// passive high-watermark capacity estimate. It only observes what real traffic
// already did (cumulative byte counters) — it never sends anything — so it costs
// zero bandwidth and never disrupts a live route. Idle intervals (no bytes) do
// NOT lower the estimate: absence of traffic is not evidence of low capacity.
// A transport carrying no traffic keeps its last observed peak.
//
// Capacity is a lower bound here: passive observation only sees what the traffic
// used, so a lightly-loaded fast link reads low until it's exercised. The active
// packet-pair probe (a later phase) fills that gap for idle transports; this
// phase gives a free, always-correct "this transport HAS done at least X".
func (mt *ManagedTransport) sampleThroughput(nowNanos int64) {
	bw := mt.GetBandwidth()

	mt.throughputMx.Lock()
	defer mt.throughputMx.Unlock()

	// First sample just seeds the baseline; a rate needs two points.
	if mt.lastBwSampleNanos == 0 {
		mt.lastBwSampleNanos = nowNanos
		mt.lastBwSampleSent = bw.SentBytes
		mt.lastBwSampleRecv = bw.RecvBytes
		return
	}
	elapsed := float64(nowNanos-mt.lastBwSampleNanos) / 1e9
	if elapsed <= 0 {
		return
	}
	// Guard counter resets (transport re-created): a backwards delta is 0.
	var d uint64
	if bw.SentBytes >= mt.lastBwSampleSent {
		d += bw.SentBytes - mt.lastBwSampleSent
	}
	if bw.RecvBytes >= mt.lastBwSampleRecv {
		d += bw.RecvBytes - mt.lastBwSampleRecv
	}
	mt.lastBwSampleNanos = nowNanos
	mt.lastBwSampleSent = bw.SentBytes
	mt.lastBwSampleRecv = bw.RecvBytes

	rate := float64(d) / elapsed
	// High-watermark: capacity is AT LEAST the best goodput ever observed. Blend
	// a new high with the prior so one spiky interval can't pin it outright.
	if rate > mt.throughputBps {
		mt.throughputBps = 0.6*rate + 0.4*mt.throughputBps
	}
}

// GetThroughputBps returns the passively-observed peak goodput estimate in
// bytes/sec (0 if the transport hasn't carried enough traffic to sample yet).
func (mt *ManagedTransport) GetThroughputBps() float64 {
	mt.throughputMx.RLock()
	defer mt.throughputMx.RUnlock()
	return mt.throughputBps
}

// transportPingInterval is how often a transport-level ping is sent.
// 60 seconds balances latency freshness against overhead (15 bytes per
// ping/pong). Bumped from 30s after profiling identified per-transport
// ticker wake-ups as the dominant scheduler cost on hub visors with
// hundreds of automatic transports — see Manager.runTransportMaintenance
// for the centralization that replaced the per-transport ping
// goroutine.
const transportPingInterval = 60 * time.Second

// pongMissThreshold is the number of consecutive transport pings with no
// intervening pong after which an ARMED (pongSeen) transport is treated as a
// dead half-open link and closed. At transportPingInterval (60s) this is ~3
// minutes of silence — long enough to ride out a brief blip or a momentarily
// slow peer, short enough that dead edges drain from TPD promptly.
const pongMissThreshold = 3

// unarmedSilenceThreshold is how long a transport that has NEVER armed (no pong
// ever seen) may receive NOTHING — no pong, no peer ping, no route data — before
// it is treated as a dead half-open link and closed. This covers the case the
// pongSeen guard intentionally skips. A live peer sends its own maintenance ping
// every transportPingInterval (60s), so a healthy unarmed transport is never
// silent this long; only a peer that has truly gone away (e.g. a browser-visor
// tab closed without a clean TCP FIN) goes fully silent. Set well above the ping
// interval so a merely-slow peer is never reaped.
const unarmedSilenceThreshold = 5 * transportPingInterval // 5 min

// Serve serves and manages the transport.
//
// Goroutine layout: the Serve goroutine runs readLoop itself, then waits
// on the done channel until close fires. The
// previous per-transport logLoop and pingLoop tickers have been
// centralized into Manager.runTransportMaintenance — on a hub visor
// with hundreds of automatic transports those two per-transport
// goroutines (plus their tickers, each waking the Go scheduler every
// 3s and 30s respectively) were the dominant runtime-scheduler cost
// even on an otherwise idle visor. The central maintenance loop
// walks all transports under one ticker apiece, dropping ~2*N
// goroutines from steady state.
func (mt *ManagedTransport) Serve(readCh chan<- routing.Packet) {
	mt.wg.Add(2)
	mt.lastRecvNanos.Store(time.Now().UnixNano()) // baseline for the unarmed-silence reaper
	log := mt.log.
		WithField("tp_id", mt.Entry.ID).
		WithField("remote_pk", mt.rPK).
		WithField("tp_index", mTpCount.Add(1))

	log.Debug("Serving.")

	defer func() {
		mt.closeWith("serve loop ended")
		// Final flush so the LogStore reflects the last byte counts
		// before the manager drops this transport from its map.
		mt.recordLog()
		log.WithField("remaining_tps", mTpCount.Add(-1)).
			Debug("Stopped serving.")
		mt.wg.Done()
	}()

	// On a datagram-capable transport (QUIC), also drain the native datagram
	// channel into the same readCh so faithful-UDP DatagramPackets the router
	// dispatches arrive over real unreliable datagrams (no HOL blocking). The
	// context is canceled when Serve returns (i.e. mt.done fires), unblocking
	// the blocking ReadDatagram.
	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	if dc, ok := datagramConnOf(tp); ok {
		mt.wg.Add(1)
		// Serve is a transport-lifetime goroutine with no request-scoped
		// parent; Background is correct here. Canceled below when Serve returns.
		ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // G118: long-lived transport goroutine
		defer cancel()
		go mt.datagramReadLoop(ctx, dc, readCh)
	}

	// readLoop returns once the transport closes, or after closing it itself.
	mt.readLoop(readCh)
	<-mt.done
}

// datagramReadLoop drains the transport's native datagram channel (QUIC) into
// readCh. Each datagram is a routing.Packet (a faithful-UDP DatagramPacket,
// end-to-end AEAD-sealed). Faithful-UDP semantics: if readCh is momentarily
// full the datagram is dropped rather than blocking, matching what a real UDP
// receiver would do under load.
func (mt *ManagedTransport) datagramReadLoop(ctx context.Context, dc network.DatagramConn, readCh chan<- routing.Packet) {
	defer mt.wg.Done()
	log := mt.log.WithField("src", "datagram_read_loop")
	for {
		b, err := dc.ReadDatagram(ctx)
		if err != nil {
			log.WithError(err).Debug("Datagram read loop stopping")
			return
		}
		if len(b) < routing.PacketHeaderSize {
			continue // runt / not a routing packet
		}
		p := routing.Packet(b)
		if n := len(b); n > routing.PacketHeaderSize {
			mt.logRecv(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
		}
		select {
		case <-mt.done:
			return
		case <-ctx.Done():
			return
		case readCh <- p:
		default:
			// readCh full — drop (faithful-UDP loss tolerance).
		}
	}
}

// dispatchQueueLen bounds the packets read but not yet dispatched on one
// transport. The reader blocks once it is full.
const dispatchQueueLen = 64

// readLoop continuously reads packets from the underlying transport
// and hands them, in order, to a dispatch goroutine that sends them to readCh.
// This is a blocking call
func (mt *ManagedTransport) readLoop(readCh chan<- routing.Packet) {
	log := mt.log.WithField("src", "read_loop")
	defer mt.wg.Done()

	// TinyGo scans goroutine stacks conservatively. Handler frames left in the
	// slots of a reader parked in Read pinned dead buffers, so dispatch elsewhere.
	queue := make(chan routing.Packet, dispatchQueueLen)
	drained := make(chan struct{})
	mt.wg.Add(1)
	go mt.dispatchLoop(queue, drained, readCh)
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			close(queue)
			<-drained
		}
	}
	defer stop()

	for {
		p, tp, err := mt.readPacket()
		if err != nil {
			// The underlying conn can be swapped under a live transport: a peer
			// that re-dials after a restart lands on the same deterministic
			// tpID, and setTransport closes the old conn to install the new one.
			// That close surfaces here as a read error on the OLD conn; treating
			// it as fatal closed the whole transport, new conn included, so the
			// peer saw its fresh transport reset moments after the handshake.
			// If a different conn is installed now, keep reading from it.
			if cur := mt.getTransport(); cur != nil && cur != tp {
				log.WithError(err).Debug("Underlying conn replaced; reading from the new one")
				mt.lastRecvNanos.Store(time.Now().UnixNano())
				continue
			}
			// Check if this is an expected shutdown error (closed pipe/connection)
			// These occur during normal shutdown and should not be logged as warnings
			errStr := err.Error()
			if strings.Contains(errStr, "closed pipe") ||
				strings.Contains(errStr, "closed network connection") ||
				errors.Is(err, io.EOF) ||
				errors.Is(err, net.ErrClosed) {
				log.WithError(err).Debug("Transport closed, stopping read loop")
			} else {
				log.WithError(err).Warn("Failed to read packet, closing transport")
			}
			stop() // dispatch what was read before the transport closes
			mt.closeWith("read: " + err.Error())
			return
		}
		select {
		case queue <- p:
		case <-mt.done:
			return
		}
	}
}

// dispatchLoop handles the packets readLoop queued, in the order read, and
// sends the router's share to readCh. It closes drained when readLoop closes
// queue or the transport closes.
func (mt *ManagedTransport) dispatchLoop(queue <-chan routing.Packet, drained chan<- struct{}, readCh chan<- routing.Packet) {
	log := mt.log.WithField("src", "read_loop")
	defer mt.wg.Done()
	defer close(drained)
	for p := range queue {
		if !mt.dispatchPacket(p) {
			continue
		}
		// Try without a timer first, since time.After costs an allocation and
		// a timer heap insert for every packet.
		select {
		case <-mt.done:
			return
		case readCh <- p:
			continue
		default:
		}
		select {
		case <-mt.done:
			return
		case readCh <- p:
		case <-time.After(30 * time.Second):
			log.Warn("Dropping packet: readCh full for 30s (application not reading)")
		}
	}
}

// tickPing is invoked once per transportPingInterval by the manager's
// central maintenance goroutine. It encapsulates the state machine the
// per-transport pingLoop used to run on its own goroutine:
//
//  1. Skip if the transport is not yet ready (mt.transport == nil).
//  2. On the first tick that finds the transport ready, stamp
//     pingReadyAtNanos atomically and fire the initial ping.
//  3. Otherwise send the periodic ping.
//  4. After the grace period elapses with no pong-derived latency,
//     invoke the RSN latency fallback exactly once.
//
// Returns quickly on non-ready transports so the maintenance loop can
// walk all transports cheaply each tick.
func (mt *ManagedTransport) tickPing() {
	if mt.getTransport() == nil {
		return
	}

	// Half-open-link detection: if the peer has answered a ping before
	// (pongSeen) but has since gone silent for pongMissThreshold
	// consecutive pings, the far end is gone while our local socket
	// still looks "open" (no RST). Close + deregister so the dead edge
	// stops being re-registered and routed through. Guarded by pongSeen
	// so peers that never implement transport ping/pong are untouched.
	if mt.pongSeen.Load() && mt.missedPongs.Load() >= pongMissThreshold {
		mt.log.WithField("missed_pongs", mt.missedPongs.Load()).
			WithField("remote", mt.Remote()).
			Warn("Transport peer stopped answering pings; closing half-open transport")
		mt.closeWith(fmt.Sprintf("no pong for %d consecutive pings", mt.missedPongs.Load()))
		return
	}

	// Unarmed-silence reaping: a transport that never armed (no pong ever) AND has
	// received NOTHING for unarmedSilenceThreshold is a dead half-open link — a
	// live peer would have sent at least its own maintenance pings. This is the
	// case the pongSeen guard above intentionally skips; without it, half-open
	// transports (e.g. browser-visor tabs that closed without a clean TCP FIN)
	// accumulated on a hub visor until the OS eventually tore the socket down.
	if !mt.pongSeen.Load() {
		if last := mt.lastRecvNanos.Load(); last > 0 && time.Since(time.Unix(0, last)) > unarmedSilenceThreshold {
			mt.log.WithField("silent_for", time.Since(time.Unix(0, last)).Truncate(time.Second).String()).
				WithField("remote", mt.Remote()).
				Warn("Unarmed transport silent past threshold; closing dead half-open link")
			mt.closeWith("unarmed peer silent for " + time.Since(time.Unix(0, last)).Truncate(time.Second).String())
			return
		}
	}

	// First time observed ready — stamp + send first ping. CAS makes
	// the stamp idempotent in case the maintenance loop ever overlaps
	// with itself (a precaution; in the current design only one
	// maintenance goroutine drives ticks).
	if mt.pingReadyAtNanos.CompareAndSwap(0, time.Now().UnixNano()) {
		mt.sendTransportPing()
		return
	}

	mt.sendTransportPing()
}

// sendTransportPing writes a transport-level ping packet. Bytes are
// logged via logSent so they show up symmetrically with the pong
// the peer's readPacket logs via logRecv.
func (mt *ManagedTransport) sendTransportPing() {
	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	if tp == nil {
		return
	}

	// Set a fresh write deadline. SetWriteDeadline is absolute and sticky
	// on the conn: WritePacket/WriteRawPacket set it to now+writeTimeout on
	// every route write, and it is NEVER cleared. Without resetting it here,
	// an idle transport that last carried route traffic > writeTimeout ago
	// writes against a deadline that already passed — so this ping fails
	// instantly with "i/o timeout" even though the link is perfectly alive.
	// That is the self-inflicted "receives fine but can't send" state that
	// piled up half-open transports on hubs (types that honor the deadline —
	// stcpr/sudph/squicr; webrtc's SetWriteDeadline is a no-op and was immune).
	if err := tp.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		mt.log.WithError(err).Debug("Failed to set ping write deadline")
	}
	p := routing.MakeTransportPingPacket(time.Now().UnixNano())
	n, err := mt.sendDig.write(tp, p)
	if err != nil {
		mt.log.WithError(err).Debug("Failed to send transport ping")
		// A persistently failing write means the link is dead in the
		// send direction — it cannot carry a route even if the peer keeps
		// dribbling data to us (which keeps the read deadline alive and,
		// with no pong reaching us, leaves pongSeen false so neither the
		// half-open nor the unarmed-silence reaper fires). Reap after
		// pongMissThreshold consecutive failures, matching the missed-pong
		// debounce. Reset happens on the first successful write below.
		if mt.pingWriteFails.Add(1) >= pongMissThreshold {
			mt.log.WithField("write_fails", mt.pingWriteFails.Load()).
				WithField("remote", mt.Remote()).
				Warn("Transport unwritable across consecutive pings; closing dead half-open link")
			mt.closeWith(fmt.Sprintf("ping unwritable %d times in a row", mt.pingWriteFails.Load()))
		}
		return
	}
	mt.pingWriteFails.Store(0)
	// Count this ping as awaiting a pong; handleTransportPong resets it.
	mt.missedPongs.Add(1)
	if n > routing.PacketHeaderSize {
		mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
	}
}

// handleTransportPing responds to a transport-level ping with a pong.
// Pong bytes are logged via logSent for the same reason as
// sendTransportPing.
func (mt *ManagedTransport) handleTransportPing(p routing.Packet) {
	payload := p.Payload()
	if len(payload) < routing.TransportPingPayloadSize {
		return
	}
	timestamp := int64(binary.BigEndian.Uint64(payload[:8])) //nolint:gosec

	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	if tp == nil {
		return
	}

	// Fresh write deadline — same stale-absolute-deadline hazard as
	// sendTransportPing (a bare Write here inherits the last route write's
	// now-passed deadline, so we fail to pong a live peer that just pinged us).
	if err := tp.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		mt.log.WithError(err).Debug("Failed to set pong write deadline")
	}
	pong := routing.MakeTransportPongPacket(timestamp)
	n, err := mt.sendDig.write(tp, pong)
	if err != nil {
		mt.log.WithError(err).Debug("Failed to send transport pong")
		return
	}
	if n > routing.PacketHeaderSize {
		mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
	}
}

// handleTransportPong processes a transport-level pong and updates latency.
func (mt *ManagedTransport) handleTransportPong(p routing.Packet) {
	payload := p.Payload()
	if len(payload) < routing.TransportPingPayloadSize {
		return
	}
	// A valid pong proves the far end is alive: arm the detector and
	// reset the miss counter, regardless of the RTT-outlier filtering
	// below (an outlier-RTT pong still proves liveness).
	mt.pongSeen.Store(true)
	mt.missedPongs.Store(0)
	mt.pingWriteFails.Store(0)
	sentAt := int64(binary.BigEndian.Uint64(payload[:8])) //nolint:gosec
	rttMs := float64(time.Now().UnixNano()-sentAt) / 1e6
	if rttMs <= 0 {
		return // clock skew, corrupted timestamp, or sub-µs RTT we can't represent
	}
	if rttMs > MaxReasonableRTTMs {
		// Pong arrived long after the ping — packet was delayed in a
		// queue, the host was suspended, or the kernel held the
		// timestamp. Accepting this would pin Max forever. SetLatency
		// re-checks the same bound; mirrored here to avoid the log.
		mt.log.WithField("rtt_ms", fmt.Sprintf("%.0f", rttMs)).Trace("Dropping outlier transport pong RTT")
		return
	}
	mt.SetLatency(rttMs)
	if mt.log.IsLevelEnabled(logging.TraceLevel) {
		mt.log.WithField("rtt_ms", fmt.Sprintf("%.2f", rttMs)).Trace("Transport ping RTT")
	}
}

const (
	// transportBwProbeTrain is how many back-to-back packets a probe sends.
	// Enough for a stable inter-arrival dispersion; the whole train is
	// transportBwProbeTrain × TransportBwProbeSize ≈ 11 KB (not a saturating
	// burst).
	transportBwProbeTrain = 8
	// maxReasonableBps rejects absurd dispersion estimates (a sub-µs span over
	// loopback/coalesced arrivals yields near-infinite bps). 10 Gbps in bytes.
	maxReasonableBps = 1.25e9
)

// dispersionBps computes the bottleneck-bandwidth estimate (bytes/sec) from a
// received packet-pair train: the bytes that arrived AFTER the first packet,
// divided by the span between the first and last arrival (a single receiver
// clock — no clock sync needed). Returns 0 when the train is too short or the
// span is non-positive. Pure function → unit-testable.
func dispersionBps(count int, firstNanos, lastNanos int64, pktSize int) float64 { //nolint:unparam // pktSize is a param for test clarity + future variable-size probes
	if count < 2 {
		return 0
	}
	spanNs := lastNanos - firstNanos
	if spanNs <= 0 {
		return 0
	}
	bytesAfterFirst := float64(count-1) * float64(pktSize)
	return bytesAfterFirst / (float64(spanNs) / 1e9)
}

// sendBwProbe sends a short back-to-back packet-pair train so the PEER can
// estimate this transport's bottleneck bandwidth from receive-side dispersion
// and report it back (handleBwAck records it). It writes ~11 KB, NOT a
// saturating burst; the caller (Manager.probeUnmeasuredTransports) gates it on
// idle + never-measured + a global rate limit so it never disrupts a live route
// or strains the fleet's bandwidth.
func (mt *ManagedTransport) sendBwProbe() {
	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	if tp == nil {
		return
	}
	probeID := mt.bwProbeID.Add(1)
	mt.bwLastProbeNanos.Store(time.Now().UnixNano())

	// Fresh write deadline — same stale-absolute-deadline hazard as the ping.
	if err := tp.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		mt.log.WithError(err).Debug("bw-probe: set write deadline")
	}
	for seq := range transportBwProbeTrain {
		p := routing.MakeTransportBwProbePacket(probeID, uint16(seq), transportBwProbeTrain) //nolint:gosec
		n, err := mt.sendDig.write(tp, p)
		if err != nil {
			mt.log.WithError(err).Debug("bw-probe: train write failed")
			return
		}
		if n > routing.PacketHeaderSize {
			mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
		}
	}
}

// handleBwProbe records the receive time of one probe-train packet; on the last
// packet of the train it computes the inter-arrival dispersion and replies with
// a TransportBwAck carrying the estimate.
func (mt *ManagedTransport) handleBwProbe(p routing.Packet) {
	probeID, _, total, ok := p.BwProbeFields()
	if !ok || total < 2 {
		return
	}
	now := time.Now().UnixNano()

	mt.bwRecvMx.Lock()
	if probeID != mt.bwRecvProbeID {
		mt.bwRecvProbeID = probeID // new train
		mt.bwRecvFirstNanos = now
		mt.bwRecvCount = 1
	} else {
		mt.bwRecvCount++
	}
	mt.bwRecvLastNanos = now
	count, first, last := mt.bwRecvCount, mt.bwRecvFirstNanos, mt.bwRecvLastNanos
	done := count >= int(total)
	if done {
		mt.bwRecvProbeID = 0 // reset for the next train
	}
	mt.bwRecvMx.Unlock()
	if !done {
		return
	}

	estBps := dispersionBps(count, first, last, routing.TransportBwProbeSize)
	if estBps <= 0 || estBps > maxReasonableBps {
		return
	}

	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	if tp == nil {
		return
	}
	if err := tp.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		mt.log.WithError(err).Debug("bw-probe: set ack write deadline")
	}
	ack := routing.MakeTransportBwAckPacket(probeID, uint64(estBps))
	if n, err := mt.sendDig.write(tp, ack); err != nil {
		mt.log.WithError(err).Debug("bw-probe: ack write failed")
	} else if n > routing.PacketHeaderSize {
		mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
	}
}

// handleBwAck folds the peer's dispersion estimate into the throughput
// high-watermark. An ACTIVE probe measures capacity, so it can raise the
// estimate above what passive traffic has yet shown.
func (mt *ManagedTransport) handleBwAck(p routing.Packet) {
	probeID, estBps, ok := p.BwAckFields()
	if !ok || probeID != mt.bwProbeID.Load() { // ignore stale / mismatched
		return
	}
	if estBps == 0 || float64(estBps) > maxReasonableBps {
		return
	}
	mt.throughputMx.Lock()
	if float64(estBps) > mt.throughputBps {
		mt.throughputBps = float64(estBps)
	}
	mt.throughputMx.Unlock()
}

func (mt *ManagedTransport) isServing() bool {
	select {
	case <-mt.done:
		return false
	default:
		return true
	}
}

// Close implements io.Closer
// It also waits for transport to stop serving before it returns.
// It only returns an error if transport status update fails.
func (mt *ManagedTransport) Close() (err error) {
	mt.closeWith("Close() called")
	mt.wg.Wait()
	return nil
}

// Closed returns true when the transport is closed
// This instance cannot be used anymore and should be discarded
func (mt *ManagedTransport) Closed() bool {
	select {
	case <-mt.done:
		return true
	default:
		return false
	}
}

// close underlying transport and queue deregistration from transport discovery.
// If queueDeletion is set (manager-level batch deletion), the transport ID is
// queued for deferred batch deletion instead of making an individual HTTP call.
func (mt *ManagedTransport) close() { mt.closeWith("closed") }

// closeWith is close with the reason recorded in the manager's transport event
// ring (visor state --select diag). The first caller's reason wins.
func (mt *ManagedTransport) closeWith(reason string) {
	if !mt.markDone() {
		return
	}
	if mt.onClose != nil {
		mt.onClose(reason)
	}
	mt.transportMx.Lock()
	close(mt.transportCh)
	if mt.transport != nil {
		if err := mt.transport.Close(); err != nil {
			mt.log.WithError(err).Warn("Failed to close underlying transport.")
		}
		mt.transport = nil
	}
	ps := mt.push
	mt.transportMx.Unlock()
	if ps != nil {
		// Not inline: closeWith can run under the manager's lock, which onEnd takes.
		go ps.finish()
	}
	if mt.queueDeletion != nil {
		mt.queueDeletion(mt.Entry.ID)
	} else {
		_ = mt.deleteFromDiscovery() //nolint:errcheck
	}
}

// closeIfUnset closes a transport that never got a connection. Another inbound
// connection of the same peer may have settled in the meantime.
func (mt *ManagedTransport) closeIfUnset(reason string) {
	if mt.getUnderlying() == nil {
		mt.closeWith(reason)
	}
}

// closeWithoutDeregister closes the transport without deregistering from TPD.
// Used when batch deregistration is done at the manager level.
func (mt *ManagedTransport) closeWithoutDeregister() {
	if !mt.markDone() {
		return
	}
	if mt.onClose != nil {
		mt.onClose("manager closing")
	}
	mt.transportMx.Lock()
	close(mt.transportCh)
	if mt.transport != nil {
		if err := mt.transport.Close(); err != nil {
			mt.log.WithError(err).Warn("Failed to close underlying transport.")
		}
		mt.transport = nil
	}
	ps := mt.push
	mt.transportMx.Unlock()
	if ps != nil {
		go ps.finish()
	}
}

// Accept accepts a new underlying transport.
func (mt *ManagedTransport) Accept(ctx context.Context, transport network.Transport) error {
	return mt.accept(ctx, transport, nil)
}

// accept is Accept with an inbound gate for the settlement handshake.
func (mt *ManagedTransport) accept(ctx context.Context, transport network.Transport, gate InboundGate) error {
	if transport.Network() != mt.Type() {
		return ErrWrongNetwork
	}

	if !mt.isServing() {
		mt.log.WithError(ErrNotServing).Debug()
		if err := transport.Close(); err != nil {
			mt.log.WithError(err).
				Warn("Failed to close newly accepted transport.")
		}
		return ErrNotServing
	}

	ctx, cancel := context.WithTimeout(ctx, time.Second*20)
	defer cancel()

	// The handshake waits for the peer, so it runs without transportMx, which
	// reads and writes of the connection in use need.
	var receivedLabel Label
	if _, ok := mt.dc.(*noopDiscoveryClient); !ok {
		mt.log.Debug("Performing settlement handshake...")
		var err error
		if receivedLabel, err = makeSettlementRespHS(gate).Do(ctx, mt.dc, transport, mt.client.SK()); err != nil {
			return fmt.Errorf("settlement handshake failed: %w", err)
		}
	} else {
		mt.log.Debug("Skipping settlement handshake for self-connection (noop discovery client)")
	}

	mt.transportMx.Lock()
	defer mt.transportMx.Unlock()
	if !mt.isServing() {
		return ErrNotServing
	}
	// Adopt the initiator's label so both ends agree on the transport's origin.
	if receivedLabel != "" {
		mt.Entry.Label = receivedLabel
	}
	mt.log.Debug("Setting underlying transport...")
	mt.setTransport(transport)
	return nil
}

// Dial dials a new underlying transport.
func (mt *ManagedTransport) Dial(ctx context.Context) error {
	mt.transportMx.Lock()
	defer mt.transportMx.Unlock()

	if !mt.isServing() {
		return ErrNotServing
	}

	if mt.transport != nil {
		return nil
	}
	return mt.dial(ctx)
}

// DialAsync is asynchronous version of dial that allows dialing in a different
// goroutine
func (mt *ManagedTransport) DialAsync(ctx context.Context, errCh chan error) {
	errCh <- mt.Dial(ctx)
}

func (mt *ManagedTransport) dial(ctx context.Context) error {
	transport, err := mt.client.Dial(ctx, mt.rPK, skyenv.TransportPort)
	if err != nil {
		return fmt.Errorf("mt.client.Dial: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, time.Second*20)
	defer cancel()

	// Skip settlement handshake for self-connections (noopDiscoveryClient)
	// Self-connections don't register to TPD and would deadlock during settlement
	if _, ok := mt.dc.(*noopDiscoveryClient); !ok {
		if _, err := MakeSettlementHS(true, mt.log, mt.Entry.Label).Do(ctx, mt.dc, transport, mt.client.SK()); err != nil {
			if closeErr := transport.Close(); closeErr != nil {
				mt.log.WithError(closeErr).Debug("Failed to close a connection that did not settle")
			}
			return fmt.Errorf("settlement handshake failed: %w", err)
		}
	} else {
		mt.log.Debug("Skipping settlement handshake for self-connection (noop discovery client)")
	}

	mt.setTransport(transport)
	return nil
}

/*
	<<< UNDERLYING TRANSPORT>>>
*/

func (mt *ManagedTransport) getTransport() network.Transport {
	if !mt.isServing() {
		return nil
	}

	mt.transportMx.Lock()
	transport := mt.transport
	mt.transportMx.Unlock()
	return transport
}

// setTransport sets 'mt.transport' (the underlying transport).
// If 'mt.transport' is already occupied, close the old one and use the new one.
// This handles stale/zombie transports where one side thinks it exists but the other doesn't.
func (mt *ManagedTransport) setTransport(newTransport network.Transport) {
	if mt.transport != nil {
		mt.log.Debug("Underlying transport already exists, closing old transport to accept new one.")
		if err := mt.transport.Close(); err != nil {
			mt.log.WithError(err).Warn("Failed to close old transport.")
		}
		mt.transport = nil
		// The peer numbers its streams from the start again after a restart.
		if mt.connReplaced != nil {
			mt.connReplaced(mt.Entry.ID)
		}
	}

	// Fresh underlying connection — reset the half-open miss counter so a
	// stale count from a prior connection can't immediately reap the new one.
	mt.missedPongs.Store(0)
	mt.pingWriteFails.Store(0)

	mt.sendDig.reset(newTransport)
	mt.recvDig.reset(newTransport)
	// Set new underlying transport.
	mt.transport = newTransport
	mt.attachPush(newTransport)
	select {
	case mt.transportCh <- struct{}{}:
		mt.log.Debug("Sent signal to 'mt.transportCh'.")
	default:
	}
}

func (mt *ManagedTransport) deleteFromDiscovery() error {
	retrier := netutil.NewRetrier(mt.log, 1*time.Second, netutil.DefaultMaxBackoff, 5, 2)
	return retrier.Do(context.Background(), func() error {
		err := mt.dc.DeleteTransport(context.Background(), mt.Entry.ID)
		if err != nil {
			mt.log.WithField("tp-id", mt.Entry.ID).WithError(err).Debug("Error deleting transport")
		}
		if _, ok := err.(net.Error); ok {
			mt.log.
				WithError(err).
				Warn("Failed to update transport status.")
			return err
		}
		if isDiscNotFound(err) {
			return nil
		}
		return err
	})
}

/*
	<<< PACKET MANAGEMENT >>>
*/

// writeTimeout bounds a single transport write so a half-open conn cannot
// park a write goroutine (and its packet buffer) forever. The write side had
// no deadline at all; this mirrors readPacket's readTimeout. It is the
// CEILING, not the value: a caller whose context carries an earlier deadline
// gets that one charged to the conn instead (see writeDeadline).
const writeTimeout = 1 * time.Minute

// writeSlot is the one-writer-at-a-time semaphore, made on first use so a
// zero-value ManagedTransport (tests build them) is usable.
func (mt *ManagedTransport) writeSlot() chan struct{} {
	mt.semOnce.Do(func() { mt.writeSem = make(chan struct{}, 1) })
	return mt.writeSem
}

// writeDeadline is the deadline to charge the underlying conn for one write:
// the transport's own ceiling, or the caller's if it asked for less. Without
// this a 2 s transit write could still hold the write slot for a minute.
func writeDeadline(ctx context.Context) time.Time {
	dl := time.Now().Add(writeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		return d
	}
	return dl
}

// WritePacket writes a packet to the remote.
// Respects context cancellation to prevent blocking forever on dead transports.
func (mt *ManagedTransport) WritePacket(ctx context.Context, packet routing.Packet) error {
	tp := mt.getUnderlying()
	if tp == nil {
		return fmt.Errorf("write packet: cannot write to transport, transport is not set up")
	}

	n, err := mt.writeTo(ctx, tp, packet)
	if err != nil && ctx.Err() == nil {
		// The underlying conn can be swapped under a live transport (#4925): a
		// peer that re-dials after a restart lands on the same deterministic
		// tpID and setTransport closes the old conn to install the new one. A
		// write that lost that race failed on a conn this transport no longer
		// uses — retry once on the one that is current now rather than take the
		// fresh conn down with the old one's error.
		if cur := mt.getUnderlying(); cur != nil && cur != tp {
			mt.log.WithError(err).Debug("Underlying conn replaced mid-write; retrying on the new one")
			tp = cur
			n, err = mt.writeTo(ctx, tp, packet)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cur := mt.getUnderlying(); cur != nil && cur != tp {
			// Swapped again while this write was in flight: the failure belongs
			// to a conn that is already gone. Report it, close nothing.
			return err
		}
		mt.closeWith("write: " + err.Error())
		return err
	}
	if n > routing.PacketHeaderSize {
		mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
	}
	return nil
}

// getUnderlying returns mt.transport without the isServing() gate getTransport
// applies, so a write can name the conn it is about to use (and the one it
// used) even as the transport is shutting down.
func (mt *ManagedTransport) getUnderlying() network.Transport {
	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	return tp
}

// writeTo writes packet to tp, holding writeSem — not transportMx — for the
// underlying write.
//
// transportMx used to be held across the whole write, and readPacket takes
// that same mutex on every read (through getTransport), so on a routed path
// every read serialized behind every in-flight write on the transport. It also
// happened to serialize writers against each other, which is a guarantee worth
// keeping: a routing packet must reach the wire as one frame, not interleaved
// with another writer's. writeSem keeps exactly that, and nothing else.
//
// A write whose ctx can end runs on writeLoop, so the caller can give up even
// when the conn is wedged; tp is passed in so writeLoop never reads the shared
// mt.transport field, which setTransport/close can mutate.
//
// Both the QUEUE and the write itself are bounded by ctx now. The deadline
// used to be set only AFTER the slot was won, on the reasoning that waiting
// for another writer should not be charged against this write — true, but it
// meant a caller could sit behind a wedged holder for a full minute with
// nothing it could do about it, which is how one stuck transit peer parked the
// router's inbound loop. A caller that says how long it is willing to wait now
// gets exactly that, and the waiting is where it gives up.
func (mt *ManagedTransport) writeTo(ctx context.Context, tp network.Transport, packet routing.Packet) (int, error) {
	// A context that cannot end leaves the caller nothing to give up on.
	if ctx.Done() == nil {
		return mt.writeLocked(ctx, tp, packet)
	}
	req := writeReq{ctx: ctx, tp: tp, packet: packet, res: make(chan writeResult, 1)}
	q := mt.writeQueue()
	mt.writePending.Add(1)
	if mt.writerRunning.CompareAndSwap(false, true) {
		go mt.writeLoop(q)
	}
	select {
	case q <- req:
		mt.writePending.Add(-1)
	case <-ctx.Done():
		mt.writePending.Add(-1)
		return 0, ctx.Err()
	case <-mt.done:
		mt.writePending.Add(-1)
		return 0, io.ErrClosedPipe
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case res := <-req.res:
		return res.n, res.err
	}
}

type writeResult struct {
	n   int
	err error
}

type writeReq struct {
	ctx    context.Context
	tp     network.Transport
	packet routing.Packet
	res    chan writeResult
}

func (mt *ManagedTransport) writeQueue() chan writeReq {
	mt.writeQOnce.Do(func() { mt.writeQ = make(chan writeReq) })
	return mt.writeQ
}

// writerIdle is how long writeLoop waits for work before it exits.
const writerIdle = 5 * time.Second

// writeLoop runs queued writes so their callers can stop waiting on a wedged
// conn. One goroutine per write would cost a thread per packet under TinyGo.
// It exits when the transport closes or after writerIdle with nothing queued.
func (mt *ManagedTransport) writeLoop(q chan writeReq) {
	idle := time.NewTicker(writerIdle)
	defer idle.Stop()
	worked := true
	for {
		select {
		case req := <-q:
			worked = true
			if err := req.ctx.Err(); err != nil {
				req.res <- writeResult{0, err}
				continue
			}
			n, err := mt.writeLocked(req.ctx, req.tp, req.packet)
			req.res <- writeResult{n, err}
		case <-idle.C:
			if worked {
				worked = false
				continue
			}
			// Stop, unless a caller is about to hand over a write.
			mt.writerRunning.Store(false)
			if mt.writePending.Load() == 0 || !mt.writerRunning.CompareAndSwap(false, true) {
				return
			}
		case <-mt.done:
			return
		}
	}
}

// writeLocked takes the write slot, then writes packet to tp under the
// deadline from ctx. A panic in the conn comes back as an error.
func (mt *ManagedTransport) writeLocked(ctx context.Context, tp network.Transport, packet routing.Packet) (n int, err error) {
	defer func() {
		if r := recover(); r != nil {
			n, err = 0, fmt.Errorf("panic in transport write: %v", r)
		}
	}()
	sem := mt.writeSlot()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	defer func() { <-sem }()
	if err := tp.SetWriteDeadline(writeDeadline(ctx)); err != nil {
		mt.log.WithError(err).Debug("Failed to set write deadline")
	}
	n, err = mt.sendDig.write(tp, packet)
	if err != nil && n > 0 && n < len(packet) {
		// The peer got part of the packet and would read the next one as its
		// rest, so this connection cannot be used any more.
		if closeErr := tp.Close(); closeErr != nil {
			mt.log.WithError(closeErr).Debug("Failed to close a connection after a cut packet")
		}
	}
	return n, err
}

// datagramConnOf returns the transport's native datagram channel (QUIC) and
// true when the underlying connection supports unreliable datagrams. Uses a
// type assertion so reliable-only transports and mocks need no interface change.
func datagramConnOf(tp network.Transport) (network.DatagramConn, bool) {
	dt, ok := tp.(interface {
		Datagram() (network.DatagramConn, bool)
	})
	if !ok {
		return nil, false
	}
	return dt.Datagram()
}

// WriteDatagram writes a (faithful-UDP) packet over the transport's native
// datagram channel when available (QUIC RFC 9221) — no head-of-line blocking,
// genuine loss tolerance. If the transport has no datagram channel, or the
// datagram send fails (e.g. the payload exceeds the path MTU), it falls back
// to the reliable stream so the packet is still delivered. The payload is
// already end-to-end AEAD-sealed by the DatagramRouteGroup; QUIC's own TLS
// adds hop-by-hop encryption to the datagram.
func (mt *ManagedTransport) WriteDatagram(ctx context.Context, packet routing.Packet) error {
	tp := mt.getUnderlying()
	if tp == nil {
		return fmt.Errorf("write datagram: cannot write to transport, transport is not set up")
	}
	if dc, ok := datagramConnOf(tp); ok {
		if err := dc.WriteDatagram(packet); err == nil {
			if n := len(packet); n > routing.PacketHeaderSize {
				mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
			}
			return nil
		}
		// Datagram send failed (too large for the path MTU, or transient) —
		// fall back to the reliable stream below so the packet still arrives.
	}
	return mt.WritePacket(ctx, packet)
}

// WriteRawPacket writes a pre-constructed packet to the transport.
// Used by the cascade handler and VStreamMux to send route-ID-0
// traffic (cascade RPC, DHT, VStream / sky_forward_conn direct
// dials).
//
// Logs the payload bytes via logSent so bandwidth accounting
// matches WritePacket's behavior. Without this, every direct-
// dial byte sent by sky_forward_conn (skysocks-client / vpn-
// client / skynet-client over a direct stcpr/sudph transport)
// was invisible to the bandwidth counters — only inbound bytes
// got counted via readPacket, producing the systematic
// "sent>>recv" or "recv>>sent" asymmetry seen on per-transport
// metrics for visors that use direct-dial heavily. The recv
// counter has always counted all packets because readPacket
// is the only inbound path.
func (mt *ManagedTransport) WriteRawPacket(packet routing.Packet) error {
	// Capture the transport, then write WITHOUT holding transportMx: a wedged
	// conn must not block here while holding the lock, which would freeze the
	// whole transport — including its own close(), getTransport(), and every
	// other method that needs the lock. WritePacket now takes the same route.
	// writeSem keeps this frame from interleaving with a routed write's.
	tp := mt.getUnderlying()
	if tp == nil {
		return fmt.Errorf("write raw packet: transport not set up")
	}
	sem := mt.writeSlot()
	sem <- struct{}{}
	if err := tp.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		mt.log.WithError(err).Debug("Failed to set write deadline")
	}
	n, err := mt.sendDig.write(tp, packet)
	<-sem
	if err != nil {
		if cur := mt.getUnderlying(); cur != nil && cur != tp {
			// The conn was swapped under this write (#4925); the error is the
			// old conn's, and closing here would take the new one down too.
			return err
		}
		mt.closeWith("raw write: " + err.Error())
		return err
	}
	if n > routing.PacketHeaderSize {
		mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
	}
	return nil
}

// WARNING: Not thread safe.
// readPacket also returns the conn the packet was read from (or that failed),
// so readLoop can tell a swapped-out conn's error from a real failure.
func (mt *ManagedTransport) readPacket() (packet routing.Packet, tp network.Transport, err error) {
	for {
		if tp = mt.getTransport(); tp != nil {
			break
		}
		select {
		case <-mt.done:
			return nil, nil, ErrNotServing
		case <-mt.transportCh:
		}
	}

	// Set a read deadline to prevent blocking forever on a half-open TCP connection.
	// Without this, a dead transport causes the readLoop goroutine to leak permanently.
	// Refreshing it costs a timer or poller wakeup, so do that only once a quarter
	// of it has passed, or when the conn under this transport changed.
	const readTimeout = 3 * time.Minute
	if now := time.Now(); tp != mt.readDeadlineTp || mt.readDeadlineAt.Sub(now) < readTimeout*3/4 {
		mt.readDeadlineTp, mt.readDeadlineAt = tp, now.Add(readTimeout)
		if err = tp.SetReadDeadline(mt.readDeadlineAt); err != nil {
			mt.log.WithError(err).Debug("Failed to set read deadline")
		}
	}

	h := mt.readHdr[:]
	if _, err = io.ReadFull(tp, h); err != nil {
		mt.log.WithError(err).Debug("Failed to read packet header.")
		return nil, tp, err
	}
	// One allocation per packet: the header and payload share the slice.
	packet = make(routing.Packet, routing.PacketHeaderSize+int(routing.Packet(h).Size()))
	copy(packet, h)
	if _, err = io.ReadFull(tp, packet[routing.PacketHeaderSize:]); err != nil {
		mt.log.WithError(err).Debug("Failed to read packet payload.")
		return nil, tp, err
	}
	mt.recvDig.add(tp, packet)
	if n := len(packet); n > routing.PacketHeaderSize {
		mt.logRecv(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
	}
	if mt.log.IsLevelEnabled(logging.TraceLevel) {
		mt.log.WithField("type", packet.Type().String()).
			WithField("rt_id", packet.RouteID()).
			WithField("size", packet.Size()).
			Trace("Received packet.")
	}
	return packet, tp, nil
}

/*
	<<< TRANSPORT LOGGING >>>
*/

func (mt *ManagedTransport) logSent(b uint64) {
	mt.logMx.Lock()
	defer mt.logMx.Unlock()

	mt.LogEntry.AddSent(b)
	mt.logUpdates.Add(1)
}

func (mt *ManagedTransport) logRecv(b uint64) {
	mt.logMx.Lock()
	defer mt.logMx.Unlock()

	mt.LogEntry.AddRecv(b)
	mt.logUpdates.Add(1)
}

// logMod flushes the number of operations performed in this transport
// and returns true if it was bigger than 0
func (mt *ManagedTransport) logMod() bool {
	if ops := mt.logUpdates.Swap(0); ops > 0 {
		if mt.log.IsLevelEnabled(logging.TraceLevel) {
			mt.log.WithField("func", "ManagedTransport.logMod").Tracef("entry log: recording %d operations", ops)
		}
		return true
	}
	return false
}

// records this transport's log, in case there is data to be logged
func (mt *ManagedTransport) recordLog() {
	if !mt.logMod() {
		return
	}

	mt.logMx.Lock()
	defer mt.logMx.Unlock()

	if err := mt.ls.Record(mt.Entry.ID, mt.LogEntry); err != nil {
		mt.log.WithError(err).Warn("Failed to record log entry.")
	}
}

// Remote returns the remote public key.
func (mt *ManagedTransport) Remote() cipher.PubKey { return mt.rPK }

// Type returns the transport type.
func (mt *ManagedTransport) Type() types.Type { return mt.client.Type() }

// RemoteIP returns the host portion of the underlying transport's
// remote raw address (e.g. "1.2.3.4" for an stcpr transport to
// 1.2.3.4:5000). Returns "" when the transport isn't serving, or
// the underlying type doesn't have an IP-shaped remote (notably
// dmsg, which relays through a server rather than directly to the
// peer). Used by the routing-policy provider's Geo() lookup so an
// operator's policy can branch on `geo.country(pk) == "ID"`.
func (mt *ManagedTransport) RemoteIP() string {
	tp := mt.getTransport()
	if tp == nil {
		return ""
	}
	addr := tp.RemoteRawAddr()
	if addr == nil {
		return ""
	}
	return hostOfRawAddr(addr.String())
}

// hostOfRawAddr is the host of a transport's raw remote address: "1.2.3.4" for
// "1.2.3.4:5000". A browser carrier reports its DIAL URL as the address instead
// — a tab's WebTransport or WebSocket conn is "https://1.2.3.4:36011/skywire" —
// and SplitHostPort rejects that, so RemoteIP was "" for every transport a
// browser visor has. Every same-host check keyed on it (sibling tunnels and mux
// legs kept off one machine) was then off in a tab, which leaned on four
// visors of one host as if they were independent relays and lost them together.
func hostOfRawAddr(s string) string {
	// URL first: SplitHostPort splits "wss://host/path" at the scheme's colon
	// and calls the host "wss".
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			return u.Hostname()
		}
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return host
	}
	return ""
}

// ConnDetails returns the underlying network.Transport's curated,
// secrets-free connection metadata (direct remote/local addr, dmsg
// relay server PK, QUIC TLS identity, webrtc ICE candidate), or nil
// when the transport isn't serving or its type exposes no details.
// The visor's TransportSummary carries this onto `cli visor state` /
// `cli tp`. No secret key is ever included.
func (mt *ManagedTransport) ConnDetails() *network.ConnDetails {
	tp := mt.getTransport()
	if tp == nil {
		return nil
	}
	d, ok := tp.(network.ConnDetailer)
	if !ok {
		return nil
	}
	cd := d.ConnDetails()
	return &cd
}

// MissedPongs is the number of transport pings sent since the last pong
// (pongMissThreshold closes the transport). For `visor state`.
func (mt *ManagedTransport) MissedPongs() int64 { return mt.missedPongs.Load() }

// PongSeen reports whether the peer has ever answered a transport ping.
func (mt *ManagedTransport) PongSeen() bool { return mt.pongSeen.Load() }

// LastRecvAt is when the read loop last received any packet (zero = never).
func (mt *ManagedTransport) LastRecvAt() time.Time {
	ns := mt.lastRecvNanos.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// Handlers names the route-ID-0 packet handlers wired on this transport. A
// transport missing one delivers that packet type to the router instead, where
// it is dropped as unknown — the #4725 failure mode, visible here per transport.
func (mt *ManagedTransport) Handlers() []string {
	var out []string
	if mt.cascadeHandler != nil {
		out = append(out, "cascade")
	}
	if mt.dhtHandler != nil {
		out = append(out, "dht")
	}
	if mt.setupRPCHandler != nil {
		out = append(out, "setup_rpc")
	}
	if mt.visorRPCHandler != nil {
		out = append(out, "visor_rpc")
	}
	if mt.skynetFwdHandler != nil {
		out = append(out, "skynet_forward")
	}
	if mt.appDirectHandler != nil {
		out = append(out, "app_direct")
	}
	return out
}

// MalformedFrames counts received frames whose type byte is outside the known
// range — the peer's framing is off. For `visor state`.
func (mt *ManagedTransport) MalformedFrames() int64 { return mt.malformedFrames.Load() }

// Attached reports whether a desk served by this visor's hypervisor opened the
// transport through /tp/ws, as against a peer dialing the transport port.
func (mt *ManagedTransport) Attached() bool {
	a, ok := mt.getTransport().(interface{ Attached() bool })
	return ok && a.Attached()
}

// dispatchPacket records p as received and handles the transport level
// packets. It reports whether p is for the router.
func (mt *ManagedTransport) dispatchPacket(p routing.Packet) bool {
	log := mt.log
	// Any received packet (pong, the peer's own ping, or route data) proves
	// the link is alive — feed the unarmed-silence reaper in tickPing.
	mt.lastRecvNanos.Store(time.Now().UnixNano())
	if !p.Type().Known() {
		mt.malformedFrames.Add(1)
		head := p
		if len(head) > 24 {
			head = head[:24]
		}
		log.WithField("type", byte(p.Type())).WithField("size", p.Size()).
			WithField("head_hex", fmt.Sprintf("%x", []byte(head))).
			Debug("Malformed frame: unknown packet type (peer framing off)")
	}
	// Intercept transport-level ping/pong before forwarding to router.
	if p.RouteID() == 0 {
		switch p.Type() {
		case routing.TransportPingPacket:
			mt.handleTransportPing(p)
			return false
		case routing.TransportPongPacket:
			mt.handleTransportPong(p)
			return false
		case routing.TransportBwProbePacket:
			mt.handleBwProbe(p)
			return false
		case routing.TransportBwAckPacket:
			mt.handleBwAck(p)
			return false
		case routing.CascadeSetupPacket, routing.CascadeAckPacket:
			if mt.cascadeHandler != nil {
				mt.cascadeHandler(p, mt)
			}
			return false
		case routing.DHTPacket:
			if mt.dhtHandler != nil {
				mt.dhtHandler(p, mt)
			}
			return false
		case routing.SetupRPCPacket:
			if mt.setupRPCHandler != nil {
				mt.setupRPCHandler(p, mt)
			}
			return false
		case routing.VisorRPCPacket:
			if mt.visorRPCHandler != nil {
				mt.visorRPCHandler(p, mt)
			}
			return false
		case routing.SkynetForwardPacket:
			if mt.skynetFwdHandler != nil {
				mt.skynetFwdHandler(p, mt)
			}
			return false
		case routing.AppDirectPacket:
			if mt.appDirectHandler != nil {
				mt.appDirectHandler(p, mt)
			}
			return false
		}
	}
	return true
}

// markDone closes done and reports whether this call did it. A bare select
// on done raced two concurrent closers into a double close.
func (mt *ManagedTransport) markDone() bool {
	closed := false
	mt.doneOnce.Do(func() {
		close(mt.done)
		closed = true
	})
	return closed
}
