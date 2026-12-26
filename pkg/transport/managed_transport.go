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
	// logWriteInterval is how often a transport's log entry is flushed. A short tick dominated
	// scheduler CPU on hubs with hundreds of transports.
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
	// Initiator records that this visor dialed the transport. It is only used for reporting.
	Initiator bool
}

// ManagedTransport manages the single transport between two edges. Either edge may request the
// initial dial.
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
	// writeSem (via writeSlot) serializes writers. It is a cancellable channel apart from
	// transportMx, which reads take, and is never taken while transportMx is held.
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
	// latencySeq counts accepted latency samples, so ProbeLatency can tell its own pong from a
	// stale record.
	latencySeq atomic.Uint64

	// Passive peak goodput observed, with no probing. throughputMx guards it, and last* hold the
	// previous sample.
	throughputBps     float64
	throughputMx      sync.RWMutex
	lastBwSampleNanos int64
	lastBwSampleSent  uint64
	lastBwSampleRecv  uint64

	// Active packet-pair probe. bwProbeID is the last train sent, and bwRecv* (under bwRecvMx)
	// track the one being received.
	bwProbeID        atomic.Uint32
	bwLastProbeNanos atomic.Int64
	bwRecvMx         sync.Mutex
	bwRecvProbeID    uint32
	bwRecvFirstNanos int64
	bwRecvLastNanos  int64
	bwRecvCount      int

	// pingReadyAtNanos is when tickPing first saw the transport ready (0 if not). It schedules
	// the first ping and gates the fallback grace period.
	pingReadyAtNanos atomic.Int64

	// pongSeen arms half-open detection on the first pong. Peers without ping/pong must never be
	// closed for missed pongs.
	pongSeen atomic.Bool
	pinging  atomic.Bool // a maintenance ping is on its way
	// missedPongs counts unanswered pings, reset by a pong or a new conn. At pongMissThreshold
	// with pongSeen, the transport is closed and deregistered.
	missedPongs atomic.Int64

	// lastRecvNanos is when readLoop last received any packet. It detects dead half-open links
	// that never armed pongSeen.
	lastRecvNanos atomic.Int64

	// Used only by the readLoop goroutine in readPacket.
	readHdr        [routing.PacketHeaderSize]byte
	readDeadlineTp network.Transport
	readDeadlineAt time.Time

	// pingWriteFails counts consecutive failed ping writes, to close links that still receive but
	// cannot send, which the other two checks miss.
	pingWriteFails atomic.Int64
	// pongPending is set while a pong waits for the write slot.
	pongPending atomic.Bool

	// malformedFrames counts packets with an unknown type byte, meaning the peer's framing is
	// off. Shown in `visor state`.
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
	// appDirectHandler handles direct app dial packets (route ID 0), so app clients can reach
	// servers without a route group.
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

// MaxReasonableRTTMs bounds an accepted latency sample, since a very late pong would pin Max.
// Router latency producers apply it too.
const MaxReasonableRTTMs = 30_000.0

// SetLatency sets the average ping latency in ms, dropping samples outside (0,
// MaxReasonableRTTMs]. Prefer SetLatencyStats.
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

// probeLatencyPoll is how often ProbeLatency re-reads the record, short enough not to inflate
// LAN RTTs.
const probeLatencyPoll = 5 * time.Millisecond

// ProbeLatency returns the RTT in ms, pinging once if there is no sample yet. An error means
// unmeasured, never a dial failure.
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

// SetLatencyStats sets the latency statistics, rejecting the whole snapshot if any field is
// outside (0, MaxReasonableRTTMs].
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

// sampleThroughput folds goodput since the last sample into a peak estimate, a lower bound on
// capacity. Idle intervals do not lower it, and it sends nothing.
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

// transportPingInterval is the transport ping period. Longer than 30s because per-transport
// wake-ups dominated scheduler cost on hubs.
const transportPingInterval = 60 * time.Second

// pongMissThreshold is the unanswered pings in a row after which an armed transport is closed
// as a dead half-open link.
const pongMissThreshold = 3

// unarmedSilenceThreshold closes a never-armed transport that receives nothing this long. It
// is well above the ping interval so slow peers are safe.
const unarmedSilenceThreshold = 5 * transportPingInterval // 5 min

// Serve runs readLoop and waits for close. Logging and pings are in
// Manager.runTransportMaintenance, to avoid goroutines per transport.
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

	// On datagram transports (QUIC), also drain native datagrams into readCh until Serve returns
	// and cancels the context.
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

// datagramReadLoop moves native datagrams into readCh, dropping them when it is full, as a
// UDP receiver would.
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

// readLoop reads packets and hands them in order to the dispatch goroutine for readCh. It
// blocks.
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
			// A re-dialing peer makes setTransport close the old conn, which errors here. If a new conn
			// is installed, keep reading rather than close the transport (#4925).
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

// dispatchLoop handles queued packets in order and sends the router's share to readCh. It
// closes drained when the queue or transport closes.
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

// tickPing runs once per transportPingInterval from central maintenance. It pings ready
// transports and runs the RSN latency fallback once after the grace period.
func (mt *ManagedTransport) tickPing() {
	if mt.getTransport() == nil {
		return
	}

	// Close an armed transport after pongMissThreshold missed pongs, as the far end is gone
	// though the socket looks open. Peers without pong are untouched.
	if mt.pongSeen.Load() && mt.missedPongs.Load() >= pongMissThreshold {
		mt.log.WithField("missed_pongs", mt.missedPongs.Load()).
			WithField("remote", mt.Remote()).
			Warn("Transport peer stopped answering pings; closing half-open transport")
		mt.closeWith(fmt.Sprintf("no pong for %d consecutive pings", mt.missedPongs.Load()))
		return
	}

	// A never-armed transport that received nothing for unarmedSilenceThreshold is dead, as live
	// peers send their own pings.
	if !mt.pongSeen.Load() {
		if last := mt.lastRecvNanos.Load(); last > 0 && time.Since(time.Unix(0, last)) > unarmedSilenceThreshold {
			mt.log.WithField("silent_for", time.Since(time.Unix(0, last)).Truncate(time.Second).String()).
				WithField("remote", mt.Remote()).
				Warn("Unarmed transport silent past threshold; closing dead half-open link")
			mt.closeWith("unarmed peer silent for " + time.Since(time.Unix(0, last)).Truncate(time.Second).String())
			return
		}
	}

	// First time ready, stamp and ping. CAS keeps this idempotent if ticks ever overlap.
	if mt.pingReadyAtNanos.CompareAndSwap(0, time.Now().UnixNano()) {
		mt.sendTransportPing()
		return
	}

	mt.sendTransportPing()
}

// sendTransportPing writes a ping packet and logs its bytes via logSent.
func (mt *ManagedTransport) sendTransportPing() {
	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	if tp == nil {
		return
	}

	p := routing.MakeTransportPingPacket(time.Now().UnixNano())
	n, err := mt.writeProbe(tp, p)
	if err != nil {
		mt.log.WithError(err).Debug("Failed to send transport ping")
		// Persistent write failures mean a dead send direction that the other reapers miss, so reap
		// after pongMissThreshold in a row.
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

// handleTransportPing replies to a ping with a pong, logged via logSent.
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

	// This is the read loop, which must not wait for a write in progress. One
	// late pong is enough, so further pings are not answered until it is out.
	if !mt.pongPending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer mt.pongPending.Store(false)
		n, err := mt.writeProbe(tp, routing.MakeTransportPongPacket(timestamp))
		if err != nil {
			mt.log.WithError(err).Debug("Failed to send transport pong")
			return
		}
		if n > routing.PacketHeaderSize {
			mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
		}
	}()
}

// writeProbe writes one of the transport's own packets. It takes the write
// slot, so it does not move the deadline of a route write in progress.
func (mt *ManagedTransport) writeProbe(tp network.Transport, packet routing.Packet) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return mt.writeLocked(ctx, tp, packet)
}

// handleTransportPong processes a transport-level pong and updates latency.
func (mt *ManagedTransport) handleTransportPong(p routing.Packet) {
	payload := p.Payload()
	if len(payload) < routing.TransportPingPayloadSize {
		return
	}
	// Any valid pong proves liveness, even with an outlier RTT.
	mt.pongSeen.Store(true)
	mt.missedPongs.Store(0)
	mt.pingWriteFails.Store(0)
	sentAt := int64(binary.BigEndian.Uint64(payload[:8])) //nolint:gosec
	rttMs := float64(time.Now().UnixNano()-sentAt) / 1e6
	if rttMs <= 0 {
		return // clock skew, corrupted timestamp, or sub-µs RTT we can't represent
	}
	if rttMs > MaxReasonableRTTMs {
		// A very late pong would pin Max. SetLatency checks the same bound, mirrored here to avoid
		// the log.
		mt.log.WithField("rtt_ms", fmt.Sprintf("%.0f", rttMs)).Trace("Dropping outlier transport pong RTT")
		return
	}
	mt.SetLatency(rttMs)
	if mt.log.IsLevelEnabled(logging.TraceLevel) {
		mt.log.WithField("rtt_ms", fmt.Sprintf("%.2f", rttMs)).Trace("Transport ping RTT")
	}
}

const (
	// transportBwProbeTrain is the packets per probe, about 11 KB in all, so not saturating.
	transportBwProbeTrain = 8
	// maxReasonableBps rejects absurd dispersion estimates (a sub-µs span over
	// loopback/coalesced arrivals yields near-infinite bps). 10 Gbps in bytes.
	maxReasonableBps = 1.25e9
)

// dispersionBps estimates bytes/sec from a packet train, using the bytes after the first over
// the first-to-last span. Returns 0 if the train or span is too small.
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

// sendBwProbe sends a short packet train for the peer to estimate bandwidth. The caller must
// gate it on idle, unmeasured and a global rate limit.
func (mt *ManagedTransport) sendBwProbe() {
	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	if tp == nil {
		return
	}
	probeID := mt.bwProbeID.Add(1)
	mt.bwLastProbeNanos.Store(time.Now().UnixNano())

	for seq := range transportBwProbeTrain {
		p := routing.MakeTransportBwProbePacket(probeID, uint16(seq), transportBwProbeTrain) //nolint:gosec
		n, err := mt.writeProbe(tp, p)
		if err != nil {
			mt.log.WithError(err).Debug("bw-probe: train write failed")
			return
		}
		if n > routing.PacketHeaderSize {
			mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
		}
	}
}

// handleBwProbe records each probe packet's arrival and on the last one replies with a
// TransportBwAck holding the estimate.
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
	ack := routing.MakeTransportBwAckPacket(probeID, uint64(estBps))
	go func() {
		if n, err := mt.writeProbe(tp, ack); err != nil {
			mt.log.WithError(err).Debug("bw-probe: ack write failed")
		} else if n > routing.PacketHeaderSize {
			mt.logSent(uint64(n - routing.PacketHeaderSize)) //nolint:gosec
		}
	}()
}

// handleBwAck folds the peer's estimate into the throughput high-watermark.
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

// Close implements io.Closer and waits until serving stops. It errors only if the status
// update fails.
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

// close closes the transport and queues TPD deregistration, batched if queueDeletion is set.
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

// <<< UNDERLYING TRANSPORT >>>

func (mt *ManagedTransport) getTransport() network.Transport {
	if !mt.isServing() {
		return nil
	}

	mt.transportMx.Lock()
	transport := mt.transport
	mt.transportMx.Unlock()
	return transport
}

// setTransport sets mt.transport, closing any old one, which handles zombie transports that
// only one side still has.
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

// <<< PACKET MANAGEMENT >>>

// writeTimeout is the ceiling on one write, so a half-open conn cannot park it forever. An
// earlier caller deadline wins (see writeDeadline).
const writeTimeout = 1 * time.Minute

// writeSlot is the one-writer-at-a-time semaphore, made on first use so a
// zero-value ManagedTransport (tests build them) is usable.
func (mt *ManagedTransport) writeSlot() chan struct{} {
	mt.semOnce.Do(func() { mt.writeSem = make(chan struct{}, 1) })
	return mt.writeSem
}

// writeDeadline is the earlier of the transport's ceiling and the caller's deadline.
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
		// The conn may have been swapped by a re-dial (#4925), so retry once on the current one
		// rather than close it over the old conn's error.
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

// getUnderlying returns mt.transport without the isServing() gate, so writes can name their
// conn during shutdown.
func (mt *ManagedTransport) getUnderlying() network.Transport {
	mt.transportMx.Lock()
	tp := mt.transport
	mt.transportMx.Unlock()
	return tp
}

// writeTo writes packet to tp under writeSem, not transportMx, so frames do not interleave
// and reads are not blocked. ctx bounds both the queue wait and the write.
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

// writeLoop runs queued writes so callers can give up on a wedged conn, without a goroutine
// per write (a thread under TinyGo). It exits on close or after writerIdle.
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

// datagramConnOf returns the native datagram channel (QUIC) if the conn supports it.
func datagramConnOf(tp network.Transport) (network.DatagramConn, bool) {
	dt, ok := tp.(interface {
		Datagram() (network.DatagramConn, bool)
	})
	if !ok {
		return nil, false
	}
	return dt.Datagram()
}

// WriteDatagram sends over the native datagram channel (QUIC, RFC 9221), falling back to the
// reliable stream if there is none or the send fails, e.g. over MTU.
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

// WriteRawPacket writes a ready-made packet, for route-ID-0 traffic. It must log via logSent,
// or direct-dial traffic is missed by bandwidth counters.
func (mt *ManagedTransport) WriteRawPacket(packet routing.Packet) error {
	// Write without holding transportMx, so a wedged conn cannot freeze close() and other
	// methods. writeSem stops frames interleaving.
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

// Not thread safe. readPacket also returns the conn read from, so readLoop can tell a
// swapped-out conn's error from a real failure.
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

	// A read deadline stops readLoop leaking on half-open TCP. Refresh it only after a quarter
	// has passed or the conn changed, as each refresh costs a wakeup.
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

// <<< TRANSPORT LOGGING >>>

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

// RemoteIP returns the remote host, or "" when not serving or not IP-based, such as dmsg.
// Routing policy Geo() lookups use it.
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

// hostOfRawAddr returns the host of a raw remote address. Browser carriers report a dial URL,
// which SplitHostPort rejects, breaking same-host checks.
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

// ConnDetails returns secret-free connection metadata, or nil when not serving or
// unsupported. It feeds `cli visor state` and `cli tp`.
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

// Handlers names the route-ID-0 handlers wired here. Without one, its packets go to the
// router and are dropped as unknown (#4725).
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
