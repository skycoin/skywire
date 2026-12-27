// Package transport pkg/transport/vstream.go c2-net-transport
//
// VStream multiplexes streams over route ID 0 packets, and relays signed SYNs one hop, always
// on and bounded (docs/design/dmsg-bootstrap-floor.md).
package transport

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/util/deadline"
)

// VStream header constants.
const (
	VStreamHeaderSize = 8 + 33 + 1 // streamID + senderPK + flags
	// vstreamRelaySynHeaderSize is the header of a relay SYN, which appends
	// [dstPK:33][originID:8][sig:65] after the base header.
	vstreamRelaySynHeaderSize = VStreamHeaderSize + 33 + 8 + 65

	VStreamFlagData = 0x00
	VStreamFlagSyn  = 0x01
	VStreamFlagFin  = 0x02
	// VStreamFlagRelay marks a SYN destined for a third-party PK carried in
	// the extended relay header; the relay forwards it PK-addressed.
	VStreamFlagRelay = 0x04
	// VStreamFlagRelayed is set by a relay on the leg it emits, so the next
	// hop refuses to forward again (1-hop guard, mirrors dmsg's ss.isPeer).
	VStreamFlagRelayed = 0x08

	// DefaultMaxRelayedVStreams bounds concurrent relayed streams a visor
	// carries on behalf of others, so an always-on relay can't be amplified.
	DefaultMaxRelayedVStreams = 4096
)

// VStreamMux multiplexes virtual streams over route ID 0 packets, one instance per packet
// type.
type VStreamMux struct {
	log        *logging.Logger
	tm         *Manager
	packetType routing.PacketType // which route-ID-0 packet type to use

	// streams is keyed by (transport, stream id), as ids are unique only per peer pair. nextIDFor
	// parity keeps the two sides apart.
	streams   map[streamKey]*VStream
	streamsMu sync.Mutex
	streamID  atomic.Uint64

	// Counters for `visor state` (see Stats). Use typed atomics, as bare int64 fields panic on
	// 32-bit when 4-aligned.
	framesUnknownStream atomic.Int64 // DATA/FIN for a stream id we do not have
	stalledStreams      atomic.Int64 // streams closed because the reader never drained
	acceptDropped       atomic.Int64 // SYNs closed because Accept was not called in time

	// relays maps each leg (transport, stream id) to its peer leg for splicing. relayCount is
	// bounded by maxRelays.
	relays     map[relayKey]relayKey
	relaysMu   sync.Mutex
	relayCount atomic.Int64
	maxRelays  int
	// forwardTimeout is relayForwardTimeout, shorter in tests.
	forwardTimeout time.Duration

	incoming chan *VStream
	done     chan struct{}
	once     sync.Once

	// Policy hook for direct dials, set by SetDirectDialHook, nil for none. The mutex covers the
	// swap, and the hook must be thread-safe.
	directDialHookMu sync.RWMutex
	directDialHook   DirectDialHookFn
}

// NewVStreamMux creates a virtual stream multiplexer for the given packet type.
func NewVStreamMux(tm *Manager, packetType routing.PacketType, log *logging.Logger) *VStreamMux {
	m := &VStreamMux{
		log:            log,
		tm:             tm,
		packetType:     packetType,
		streams:        make(map[streamKey]*VStream),
		relays:         make(map[relayKey]relayKey),
		maxRelays:      DefaultMaxRelayedVStreams,
		forwardTimeout: relayForwardTimeout,
		incoming:       make(chan *VStream, 32),
		done:           make(chan struct{}),
	}
	// A dead transport sends no FIN, so close its streams on transport close, or they stay
	// registered forever.
	if tm != nil {
		tm.OnTransportClosed(m.CloseStreamsOnTransport)
	}
	return m
}

// CloseStreamsOnTransport closes streams and relay legs on tpID without a FIN, which would
// re-enter the manager. Returns the count.
func (m *VStreamMux) CloseStreamsOnTransport(tpID uuid.UUID) int {
	m.streamsMu.Lock()
	var dead []*VStream
	for k, s := range m.streams {
		if k.tp == tpID {
			dead = append(dead, s)
		}
	}
	m.streamsMu.Unlock()
	for _, s := range dead {
		s.closeSilently()
	}

	// Relay legs keyed on the dead transport (either direction) go too, so the
	// relay count does not drift up by one per closed transport.
	legs := m.relayLegsOn(tpID)
	for _, ab := range legs {
		if !m.teardownRelayLeg(ab[0], ab[1]) {
			continue
		}
		// A hook must not block, and this write can.
		if left := ab[1]; left.tp != tpID {
			go m.forwardRelayFrame(left, VStreamFlagFin, nil) //nolint:errcheck
		} else if left := ab[0]; left.tp != tpID {
			go m.forwardRelayFrame(left, VStreamFlagFin, nil) //nolint:errcheck
		}
	}

	if len(dead) > 0 || len(legs) > 0 {
		m.log.WithField("tp", tpID.String()).
			WithField("streams", len(dead)).
			WithField("relay_legs", len(legs)).
			Debug("vstream: transport closed; closed its streams")
	}
	return len(dead)
}

// streamKey identifies a stream on one transport. Wire ids are per peer pair.
type streamKey struct {
	tp uuid.UUID
	id uint64
}

const (
	// vstreamReadBuf is the per-stream inbound frame queue.
	vstreamReadBuf = 1024
	// vstreamAcceptTimeout bounds the wait for Accept on an inbound SYN.
	vstreamAcceptTimeout = 5 * time.Second
)

// vstreamStallTimeout is how long HandlePacket (the transport read loop)
// waits for a full queue to drain before it gives the stream up.
var vstreamStallTimeout = 30 * time.Second

// nextIDFor allocates a stream id. The larger PK uses odd ids and the other even, so the two
// ends never collide.
func (m *VStreamMux) nextIDFor(remotePK cipher.PubKey) uint64 {
	id := m.streamID.Add(1) << 1
	local := m.localPK()
	if bytes.Compare(local[:], remotePK[:]) > 0 {
		id |= 1
	}
	return id
}

// deliver queues a DATA frame, blocking the read loop when full, as frames must not be
// dropped. A reader stalled for vstreamStallTimeout is closed.
func (m *VStreamMux) deliver(stream *VStream, buf []byte) {
	stream.recvBytes.Add(int64(len(buf)))
	select {
	case <-stream.closed:
		return
	default:
	}
	if stream.rq.push(buf) {
		return
	}
	t := time.NewTimer(vstreamStallTimeout)
	defer t.Stop()
	for {
		select {
		case <-stream.rq.space:
			if stream.rq.push(buf) {
				return
			}
		case <-stream.closed:
			return
		case <-t.C:
			m.stalledStreams.Add(1)
			m.log.WithField("stream", stream.id).WithField("remote", stream.remotePK.String()).
				Warn("vstream: reader stalled; closing stream")
			stream.Close() //nolint:errcheck,gosec
			return
		}
	}
}

// offerIncoming hands a stream to Accept, closing it if not taken within
// vstreamAcceptTimeout.
func (m *VStreamMux) offerIncoming(stream *VStream, what string) {
	t := time.NewTimer(vstreamAcceptTimeout)
	defer t.Stop()
	select {
	case m.incoming <- stream:
	case <-m.done:
		stream.Close() //nolint:errcheck,gosec
	case <-t.C:
		m.acceptDropped.Add(1)
		m.log.Warn("vstream: " + what + " not accepted in time; closing")
		stream.Close() //nolint:errcheck,gosec
	}
}

func (m *VStreamMux) localPK() cipher.PubKey {
	return m.tm.Local()
}

// DirectDialHookFn can refuse a direct dial by returning an error. appName may be empty.
// relayHop means remotePK is a relay, not the destination.
type DirectDialHookFn func(remotePK cipher.PubKey, transportKind, appName string, relayHop bool) error

// SetDirectDialHook sets a hook run before every Dial, whose error fails it. The hook must be
// thread-safe.
func (m *VStreamMux) SetDirectDialHook(hook DirectDialHookFn) {
	m.directDialHookMu.Lock()
	m.directDialHook = hook
	m.directDialHookMu.Unlock()
}

func (m *VStreamMux) loadDirectDialHook() DirectDialHookFn {
	m.directDialHookMu.RLock()
	defer m.directDialHookMu.RUnlock()
	return m.directDialHook
}

// Dial opens a virtual stream to remotePK over an existing transport. appName feeds per-app
// policy, "" if unknown.
func (m *VStreamMux) Dial(remotePK cipher.PubKey, appName string) (*VStream, error) {
	// Pick the most preferred non-DMSG transport, as dmsg has no route ID 0. Taking the first
	// found let map order decide.
	var targetTp *ManagedTransport
	bestRank := math.MaxInt
	m.tm.WalkTransports(func(tp *ManagedTransport) bool {
		if tp.Remote() != remotePK || tp.Closed() || tp.Type() == "dmsg" {
			return true
		}
		if rank := types.TypePreference(tp.Type()); rank < bestRank {
			bestRank, targetTp = rank, tp
		}
		return true
	})
	if targetTp == nil {
		return nil, fmt.Errorf("vstream: no non-DMSG transport to %s", remotePK.String())
	}

	// Let the routing policy refuse the direct dial.
	if hook := m.loadDirectDialHook(); hook != nil {
		if err := hook(remotePK, string(targetTp.Type()), appName, false); err != nil {
			m.log.WithField("remote", remotePK.String()).
				WithField("type", targetTp.Type()).
				WithError(err).
				Debug("VStreamMux: dial refused by routing policy")
			return nil, err
		}
	}

	m.log.WithField("tp", targetTp.Entry.ID.String()).
		WithField("type", targetTp.Type()).
		WithField("remote", remotePK.String()).
		Debug("VStreamMux: dialing on transport")

	return m.DialOnTransportAs(targetTp, appName)
}

// EnsureLocalTransport makes a transport Dial can use to a peer on the local
// network, as Manager.EnsureLocalTransport does.
func (m *VStreamMux) EnsureLocalTransport(ctx context.Context, remotePK cipher.PubKey) error {
	return m.tm.EnsureLocalTransport(ctx, remotePK)
}

// DialByTransportID opens a stream to remotePK on that one transport, with Dial's DMSG and
// closed rules.
func (m *VStreamMux) DialByTransportID(remotePK cipher.PubKey, tpID uuid.UUID) (*VStream, error) {
	var targetTp *ManagedTransport
	m.tm.WalkTransports(func(tp *ManagedTransport) bool {
		if tp.Entry.ID == tpID && tp.Remote() == remotePK && !tp.Closed() && tp.Type() != "dmsg" {
			targetTp = tp
			return false
		}
		return true
	})
	if targetTp == nil {
		return nil, fmt.Errorf("vstream: transport %s to %s not found or unusable", tpID, remotePK.String())
	}

	m.log.WithField("tp", targetTp.Entry.ID.String()).
		WithField("type", targetTp.Type()).
		WithField("remote", remotePK.String()).
		Debug("VStreamMux: dialing on pinned transport (by ID)")

	return m.DialOnTransport(targetTp)
}

// DialOnTransport opens a virtual stream on a specific transport.
func (m *VStreamMux) DialOnTransport(tp *ManagedTransport) (*VStream, error) {
	return m.DialOnTransportAs(tp, "")
}

// DialOnTransportAs is DialOnTransport that records the app for StreamInfo.
func (m *VStreamMux) DialOnTransportAs(tp *ManagedTransport, appName string) (*VStream, error) {
	id := m.nextIDFor(tp.Remote())
	stream := &VStream{
		id:       id,
		remotePK: tp.Remote(),
		tpID:     tp.Entry.ID,
		appName:  appName,
		openedAt: time.Now(),
		rq:       newFrameQueue(),
		closed:   make(chan struct{}),
		mux:      m,
	}

	m.streamsMu.Lock()
	m.streams[streamKey{tp.Entry.ID, id}] = stream
	m.streamsMu.Unlock()

	// Send SYN.
	if err := stream.sendFlag(VStreamFlagSyn, nil); err != nil {
		stream.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("vstream: send SYN: %w", err)
	}

	return stream, nil
}

// HandlePacket processes an incoming route ID 0 packet for this mux.
// Register this as the handler for the appropriate packet type.
func (m *VStreamMux) HandlePacket(p routing.Packet, mt *ManagedTransport) {
	payload := p.Payload()
	if len(payload) < VStreamHeaderSize {
		return
	}
	streamID := binary.BigEndian.Uint64(payload[:8])
	var remotePK cipher.PubKey
	copy(remotePK[:], payload[8:41])
	flags := payload[41]
	data := payload[VStreamHeaderSize:]

	// Splice DATA and FIN to the paired relay leg first, as relayed streams are never local.
	inKey := relayKey{tp: mt.Entry.ID, streamID: streamID}
	if peer, ok := m.lookupRelayLeg(inKey); ok {
		if flags&VStreamFlagFin != 0 {
			m.teardownRelayLeg(inKey, peer)
			go m.forwardRelayFrame(peer, VStreamFlagFin, nil) //nolint:errcheck
			return
		}
		if err := m.forwardRelayFrame(peer, VStreamFlagData, data); err != nil {
			m.closeRelaysAfterFailure(inKey, peer, err)
		}
		return
	}

	// Relay SYN: a new stream addressed to a third-party PK. Verify, then
	// either terminate locally (we are the destination) or forward.
	if flags&VStreamFlagSyn != 0 && flags&VStreamFlagRelay != 0 {
		m.handleRelaySyn(mt, streamID, remotePK, flags, payload)
		return
	}

	switch {
	case flags&VStreamFlagSyn != 0:
		// Only a relayed SYN, which is signed, may name another sender.
		if remotePK != mt.Remote() {
			m.log.WithField("remote", mt.Remote().String()).Warn("vstream: sender key is not the transport's peer; refusing")
			m.refuseRelaySyn(mt, streamID)
			return
		}
		stream := &VStream{
			id:       streamID,
			remotePK: remotePK,
			tpID:     mt.Entry.ID,
			rq:       newFrameQueue(),
			closed:   make(chan struct{}),
			mux:      m,
		}
		m.streamsMu.Lock()
		m.streams[streamKey{mt.Entry.ID, streamID}] = stream
		m.streamsMu.Unlock()
		m.offerIncoming(stream, "incoming stream")

	case flags&VStreamFlagFin != 0:
		key := streamKey{mt.Entry.ID, streamID}
		m.streamsMu.Lock()
		stream, ok := m.streams[key]
		if ok {
			delete(m.streams, key)
		}
		m.streamsMu.Unlock()
		if ok {
			stream.Close() //nolint:errcheck,gosec
		} else {
			m.framesUnknownStream.Add(1)
		}

	default: // DATA
		m.streamsMu.Lock()
		stream, ok := m.streams[streamKey{mt.Entry.ID, streamID}]
		m.streamsMu.Unlock()
		if !ok {
			m.framesUnknownStream.Add(1)
			return
		}
		buf := make([]byte, len(data))
		copy(buf, data)
		m.deliver(stream, buf)
	}
}

// Accept returns the next incoming virtual stream.
func (m *VStreamMux) Accept() (*VStream, error) {
	select {
	case s := <-m.incoming:
		return s, nil
	case <-m.done:
		return nil, net.ErrClosed
	}
}

// Close shuts down the mux and all streams.
func (m *VStreamMux) Close() error {
	m.once.Do(func() {
		close(m.done)
		// Close without holding the lock, as VStream.Close takes it and would self-deadlock.
		m.streamsMu.Lock()
		streams := make([]*VStream, 0, len(m.streams))
		for _, s := range m.streams {
			streams = append(streams, s)
		}
		m.streamsMu.Unlock()
		for _, s := range streams {
			s.Close() //nolint:errcheck,gosec
		}
	})
	return nil
}

// VStream is a virtual bidirectional connection over route ID 0 packets.
type VStream struct {
	id uint64
	// appName is the opening app, or direct 0-hop sessions would be invisible to status surfaces.
	appName  string
	openedAt time.Time
	// sentBytes and recvBytes are payload counters. Use typed atomics, as bare int64 panics on
	// 32-bit here.
	sentBytes atomic.Int64
	recvBytes atomic.Int64
	remotePK  cipher.PubKey
	tpID      uuid.UUID
	rq        frameQueue
	readLeft  []byte // leftover from partial read
	closed    chan struct{}
	once      sync.Once
	mux       *VStreamMux

	readDeadline  streamDeadline
	writeDeadline streamDeadline
	// e2e is set on a relayed stream once its Noise handshake is done.
	e2e *noise.ReadWriter
}

// streamDeadline is a deadline that is made when it is first set. Most streams never set one.
type streamDeadline struct {
	mx   sync.Mutex
	pipe *deadline.PipeDeadline
}

func (d *streamDeadline) set(t time.Time) {
	d.mx.Lock()
	defer d.mx.Unlock()
	if d.pipe == nil {
		pipe := deadline.MakePipeDeadline()
		d.pipe = &pipe
	}
	d.pipe.Set(t)
}

// passed returns a channel that is closed once the deadline has passed.
func (d *streamDeadline) passed() <-chan struct{} {
	d.mx.Lock()
	defer d.mx.Unlock()
	if d.pipe == nil {
		pipe := deadline.MakePipeDeadline()
		d.pipe = &pipe
	}
	return d.pipe.Wait()
}

// SetDeadline implements net.Conn.
func (s *VStream) SetDeadline(t time.Time) error {
	return errors.Join(s.SetReadDeadline(t), s.SetWriteDeadline(t))
}

// SetReadDeadline implements net.Conn. It also ends a Read that is waiting.
func (s *VStream) SetReadDeadline(t time.Time) error {
	if s != nil {
		s.readDeadline.set(t)
	}
	return nil
}

// SetWriteDeadline implements net.Conn. It is checked before each frame, since a frame cut
// short would break the transport for the other streams.
func (s *VStream) SetWriteDeadline(t time.Time) error {
	if s != nil {
		s.writeDeadline.set(t)
	}
	return nil
}

// Read implements io.Reader. A relayed stream is read through its end to end
// Noise session, see secure.
func (s *VStream) Read(p []byte) (int, error) {
	if s.e2e != nil {
		return s.e2e.Read(p)
	}
	return s.readRaw(p)
}

// readRaw reads the frames as they arrived. Handles partial reads correctly.
func (s *VStream) readRaw(p []byte) (int, error) {
	passed := s.readDeadline.passed()
	select {
	case <-passed:
		return 0, os.ErrDeadlineExceeded
	default:
	}
	// Return leftover data from previous read first.
	if len(s.readLeft) > 0 {
		n := copy(p, s.readLeft)
		s.readLeft = s.readLeft[n:]
		return n, nil
	}

	for {
		if data, ok := s.rq.pop(); ok {
			return s.take(p, data), nil
		}
		select {
		case <-s.rq.ready:
		case <-passed:
			return 0, os.ErrDeadlineExceeded
		case <-s.closed:
			// Deliver frames queued before the FIN before returning EOF.
			if data, ok := s.rq.pop(); ok {
				return s.take(p, data), nil
			}
			return 0, io.EOF
		}
	}
}

// take copies one queued frame into p, keeping what does not fit for the next
// Read.
func (s *VStream) take(p, data []byte) int {
	n := copy(p, data)
	if n < len(data) {
		s.readLeft = data[n:]
	}
	return n
}

// vstreamMaxData is the most payload per DATA frame, as the packet size field is 16 bits and
// includes the header.
const vstreamMaxData = math.MaxUint16 - VStreamHeaderSize

// Write splits p into frames of at most vstreamMaxData, as a larger one truncates the 16-bit
// size and corrupts the session.
func (s *VStream) Write(p []byte) (int, error) {
	if s.e2e != nil {
		return s.e2e.Write(p)
	}
	return s.writeRaw(p)
}

func (s *VStream) writeRaw(p []byte) (int, error) {
	n := 0
	passed := s.writeDeadline.passed()
	for len(p) > 0 {
		select {
		case <-passed:
			return n, os.ErrDeadlineExceeded
		default:
		}
		chunk := p
		if len(chunk) > vstreamMaxData {
			chunk = p[:vstreamMaxData]
		}
		if err := s.sendFlag(VStreamFlagData, chunk); err != nil {
			return n, err
		}
		s.sentBytes.Add(int64(len(chunk)))
		n += len(chunk)
		p = p[len(chunk):]
	}
	return n, nil
}

// Close closes the virtual stream. A nil stream is already closed: an
// interface holding a failed dial's nil *VStream must not crash the visor.
func (s *VStream) Close() error {
	if s == nil {
		return nil
	}
	s.once.Do(func() {
		close(s.closed)
		s.mux.streamsMu.Lock()
		s.mux.forget(s)
		s.mux.streamsMu.Unlock()
		// Best-effort FIN — don't block if transport is dead.
		s.sendFlag(VStreamFlagFin, nil) //nolint:errcheck,gosec
	})
	return nil
}

// forget takes s off the map, unless a newer stream has its id already.
// Caller holds streamsMu.
func (m *VStreamMux) forget(s *VStream) {
	key := streamKey{s.tpID, s.id}
	if m.streams[key] == s {
		delete(m.streams, key)
	}
}

// closeSilently is Close without the FIN, for a dead transport. It shares Close's sync.Once.
func (s *VStream) closeSilently() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		close(s.closed)
		s.mux.streamsMu.Lock()
		s.mux.forget(s)
		s.mux.streamsMu.Unlock()
	})
}

// RemotePK returns the remote peer's public key.
func (s *VStream) RemotePK() cipher.PubKey {
	return s.remotePK
}

// TransportID returns the ID of the transport the stream rides.
func (s *VStream) TransportID() uuid.UUID {
	return s.tpID
}

func (s *VStream) sendFlag(flag byte, data []byte) error {
	select {
	case <-s.closed:
		if flag != VStreamFlagFin {
			return io.ErrClosedPipe
		}
	default:
	}

	tp, err := s.mux.tm.GetTransportByID(s.tpID)
	if err != nil {
		return fmt.Errorf("vstream write: transport %s: %w", s.tpID, err)
	}

	if len(data) > vstreamMaxData {
		return fmt.Errorf("vstream write: frame of %d bytes exceeds %d", len(data), vstreamMaxData)
	}
	localPK := s.mux.localPK()
	n := VStreamHeaderSize + len(data)
	pkt := make(routing.Packet, routing.PacketHeaderSize+n)
	pkt[routing.PacketTypeOffset] = byte(s.mux.packetType)
	binary.BigEndian.PutUint16(pkt[routing.PacketPayloadSizeOffset:], uint16(n)) //nolint:gosec
	payload := pkt[routing.PacketPayloadOffset:]
	binary.BigEndian.PutUint64(payload[:8], s.id)
	copy(payload[8:41], localPK[:])
	payload[41] = flag
	copy(payload[VStreamHeaderSize:], data)

	return tp.WriteRawPacket(pkt)
}

// VStreamMuxStats is the mux's `visor state` view: what the logs used to be the
// only window on. Counters are cumulative since start.
type VStreamMuxStats struct {
	PacketType          string `json:"packet_type"`
	Streams             int    `json:"streams"`
	RelayLegs           int64  `json:"relay_legs"`
	FramesUnknownStream int64  `json:"frames_unknown_stream"`
	StalledStreams      int64  `json:"stalled_streams"`
	AcceptDropped       int64  `json:"accept_dropped"`
	// ReadBufCap is the per-stream inbound frame queue's capacity; every
	// stream on the mux has the same one (vstreamReadBuf).
	ReadBufCap int `json:"read_buf_cap"`
	// ReadBufMaxLen is the deepest live queue. Near ReadBufCap the reader, not the network,
	// limits throughput.
	ReadBufMaxLen int `json:"read_buf_max_len"`
	// ReadBufNearFull counts streams whose queue is at least 90% full.
	ReadBufNearFull int `json:"read_buf_near_full"`
}

// readBufNearFullNum/Den express the "near full" threshold (90%) as a ratio, so
// the test is integer-exact for any capacity.
const (
	readBufNearFullNum = 9
	readBufNearFullDen = 10
)

// Stats snapshots the counters. Rising FramesUnknownStream means a lost handler (see
// applyHandlers) or id collisions.
func (m *VStreamMux) Stats() VStreamMuxStats {
	m.streamsMu.Lock()
	n := len(m.streams)
	maxLen, nearFull := 0, 0
	for _, s := range m.streams {
		l := s.rq.len()
		if l > maxLen {
			maxLen = l
		}
		if l*readBufNearFullDen >= vstreamReadBuf*readBufNearFullNum {
			nearFull++
		}
	}
	m.streamsMu.Unlock()
	return VStreamMuxStats{
		PacketType:          m.packetType.String(),
		Streams:             n,
		RelayLegs:           m.relayCount.Load(),
		FramesUnknownStream: m.framesUnknownStream.Load(),
		StalledStreams:      m.stalledStreams.Load(),
		AcceptDropped:       m.acceptDropped.Load(),
		ReadBufCap:          vstreamReadBuf,
		ReadBufMaxLen:       maxLen,
		ReadBufNearFull:     nearFull,
	}
}

// VStreamInfo describes a live direct (0-hop) stream, the counterpart of MuxInfo for dials
// that build no route group.
type VStreamInfo struct {
	AppName   string        `json:"app_name,omitempty"`
	RemotePK  cipher.PubKey `json:"remote_pk"`
	TpID      uuid.UUID     `json:"transport_id"`
	StreamID  uint64        `json:"stream_id"`
	SentBytes uint64        `json:"sent_bytes"`
	RecvBytes uint64        `json:"recv_bytes"`
	UptimeMS  int64         `json:"uptime_ms"`
	// ReadBufLen and ReadBufCap are the inbound frame queue. Near Cap, the reader back-pressures
	// the whole transport.
	ReadBufLen int `json:"read_buf_len"`
	ReadBufCap int `json:"read_buf_cap"`
}

// StreamInfo snapshots every live stream on this mux. Pass a non-empty appName
// to report only that app's streams; "" reports all of them.
func (m *VStreamMux) StreamInfo(appName string) []VStreamInfo {
	m.streamsMu.Lock()
	streams := make([]*VStream, 0, len(m.streams))
	for _, s := range m.streams {
		streams = append(streams, s)
	}
	m.streamsMu.Unlock()

	now := time.Now()
	out := make([]VStreamInfo, 0, len(streams))
	for _, s := range streams {
		if appName != "" && s.appName != appName {
			continue
		}
		var uptime int64
		if !s.openedAt.IsZero() {
			uptime = now.Sub(s.openedAt).Milliseconds()
		}
		out = append(out, VStreamInfo{
			AppName:    s.appName,
			RemotePK:   s.remotePK,
			TpID:       s.tpID,
			StreamID:   s.id,
			SentBytes:  nonNegativeCount(s.sentBytes.Load()),
			RecvBytes:  nonNegativeCount(s.recvBytes.Load()),
			UptimeMS:   uptime,
			ReadBufLen: s.rq.len(),
			ReadBufCap: vstreamReadBuf,
		})
	}
	slices.SortFunc(out, func(a, b VStreamInfo) int {
		return cmp.Or(
			cmp.Compare(a.AppName, b.AppName),
			cmp.Compare(a.StreamID, b.StreamID),
		)
	})
	return out
}

// nonNegativeCount converts a counter to uint64. The clamp never fires but makes it provably
// safe.
func nonNegativeCount(n int64) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}

// Direct reports whether the stream came over its own peer's transport. Relayed ones use the
// relay's and are noise encrypted end to end.
func (s *VStream) Direct() bool {
	if s.mux == nil || s.mux.tm == nil {
		return false
	}
	tp := s.mux.tm.Transport(s.tpID)
	return tp != nil && tp.Remote() == s.remotePK
}
