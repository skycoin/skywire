// Package transport pkg/transport/vstream.go c2-net-transport
//
// VStream provides virtual bidirectional streams over route ID 0 transport
// packets. Used by the cascade RPC relay and DHT transport layer to multiplex
// multiple logical connections over a single managed transport.
//
// Wire format per packet: [streamID:8][senderPK:33][flags:1][data...]
// Flags: 0x00=data, 0x01=SYN (new stream), 0x02=FIN (close)
//
// A visor also acts as a dmsg-server-style RELAY over its skynet transports:
// a SYN carrying the Relay flag names a third-party destination PK and is
// signed by the originator. If the destination is not this visor and a direct
// transport to it exists, the SYN is forwarded (byte-spliced) to that peer —
// PK-addressed forwarding with no route, mirroring the dmsg server's
// forwardViaPeer/bridgeStream. Relaying is always on and bounded (1-hop guard
// via the Relayed flag + a concurrent-relay cap); it is not configurable off.
// See pkg/transport/vstream_relay.go and docs/design/dmsg-bootstrap-floor.md.
//
// Relay SYN wire format:
//
//	[streamID:8][senderPK:33][flags:1][dstPK:33][originID:8][sig:65]
//
// where sig = sign_senderSK(originID || senderPK || dstPK). originID is the
// originator's own stream id, preserved end-to-end (the relay remaps streamID
// but not originID) so the signature verifies at the destination.
package transport

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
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

// VStreamMux multiplexes virtual streams over route ID 0 packets.
// Multiple instances can coexist (one per packet type, e.g., DHTPacket
// for DHT, CascadeSetupPacket for RSN relay).
type VStreamMux struct {
	log        *logging.Logger
	tm         *Manager
	packetType routing.PacketType // which route-ID-0 packet type to use

	// streams is keyed by (transport, wire stream id): ids are only unique
	// per peer pair, and both ends allocate them. Local ids take the parity
	// nextIDFor derives from the two PKs, so a stream this side opened can
	// never collide with one the peer opened on the same transport.
	streams   map[streamKey]*VStream
	streamsMu sync.Mutex
	streamID  atomic.Uint64

	// Counters for `visor state` (see Stats).
	//
	// The TYPED atomics, not int64 + atomic.AddInt64: a bare 64-bit field is
	// only 4-byte aligned inside a struct on 32-bit ARM and 386, and a 64-bit
	// atomic on a 4-aligned address panics the process with "unaligned 64-bit
	// atomic operation". atomic.Int64/Uint64 embed the runtime's align64 marker,
	// so the compiler places them correctly on every GOARCH.
	framesUnknownStream atomic.Int64 // DATA/FIN for a stream id we do not have
	stalledStreams      atomic.Int64 // streams closed because the reader never drained
	acceptDropped       atomic.Int64 // SYNs closed because Accept was not called in time

	// relays holds active relay legs keyed by (inbound transport, wire
	// streamID). Each direction of a bridged stream is registered pointing
	// at its peer leg, so a DATA/FIN frame arriving on either transport is
	// spliced to the other. relayCount is the live count (atomic), bounded
	// by maxRelays.
	relays     map[relayKey]relayKey
	relaysMu   sync.Mutex
	relayCount atomic.Int64
	maxRelays  int

	incoming chan *VStream
	done     chan struct{}
	once     sync.Once

	// Routing-policy hook for direct dials. Set via
	// SetDirectDialHook; nil = no policy check. Read on every
	// Dial; the RWMutex covers the swap (hook itself must be
	// thread-safe).
	directDialHookMu sync.RWMutex
	directDialHook   DirectDialHookFn
}

// NewVStreamMux creates a virtual stream multiplexer for the given packet type.
func NewVStreamMux(tm *Manager, packetType routing.PacketType, log *logging.Logger) *VStreamMux {
	m := &VStreamMux{
		log:        log,
		tm:         tm,
		packetType: packetType,
		streams:    make(map[streamKey]*VStream),
		relays:     make(map[relayKey]relayKey),
		maxRelays:  DefaultMaxRelayedVStreams,
		incoming:   make(chan *VStream, 32),
		done:       make(chan struct{}),
	}
	// A stream is removed from m.streams only by VStream.Close — called by the
	// local reader, or by the peer's FIN. A transport that goes away sends
	// neither: the peer cannot FIN over a dead link, and the local reader is
	// parked in Read on a queue that will never receive again. So without this
	// every stream that rode a closed transport stayed registered for the life
	// of the visor, holding its 1024-frame queue and never handing its reader
	// an EOF. Transports are ephemeral and churn constantly, which is why the
	// app_direct mux accumulated dozens of "live" streams on a visor running
	// no direct app at all.
	if tm != nil {
		tm.OnTransportClosed(m.CloseStreamsOnTransport)
	}
	return m
}

// CloseStreamsOnTransport closes every stream and relay leg riding tpID,
// returning how many streams it closed. Registered with the transport manager
// by NewVStreamMux and fired once per transport close.
//
// The streams are closed WITHOUT a FIN: the transport they would go out on is
// the one that just died. That also keeps this callable from the manager's
// close path — sending would re-enter the manager to look the transport up.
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
	m.relaysMu.Lock()
	var legs [][2]relayKey
	for a, b := range m.relays {
		if a.tp == tpID || b.tp == tpID {
			legs = append(legs, [2]relayKey{a, b})
		}
	}
	m.relaysMu.Unlock()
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

// nextIDFor allocates a wire stream id for a stream this side opens to
// remotePK. Both ends of a transport allocate ids, and the map is keyed per
// transport, so the two allocators must not overlap: the side with the larger
// PK uses odd ids, the other even. Before this both used a plain counter and,
// with both sides freshly started, a tab's relay session and its host's RPC
// dial to the tab got the same id — frames crossed streams and yamux died
// with "invalid protocol version".
func (m *VStreamMux) nextIDFor(remotePK cipher.PubKey) uint64 {
	id := m.streamID.Add(1) << 1
	local := m.localPK()
	if bytes.Compare(local[:], remotePK[:]) > 0 {
		id |= 1
	}
	return id
}

// deliver queues one inbound DATA frame for the stream's reader, blocking the
// transport's read loop (back-pressure) while the queue is full. A VStream
// carries yamux/Noise sessions that assume a reliable ordered byte stream, so
// a frame must never be dropped: that corrupts the session instead of closing
// it. A reader that drains nothing for vstreamStallTimeout is dead — close the
// stream so the peer sees EOF and the read loop is freed.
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

// offerIncoming hands an inbound stream to Accept, waiting up to
// vstreamAcceptTimeout for the accept loop; a mux nobody accepts from closes
// the stream (counted) instead of leaking it.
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

// DirectDialHookFn is the policy hook fired before a VStreamMux
// direct dial. Returns a non-nil error to refuse the dial (the
// error surfaces as the Dial return). Pass through a non-error
// nil return to allow. nil hook = no policy check.
//
// appName is the originating app's name (skysocks-client,
// vpn-client, etc.) when the caller supplied one — empty when
// not threaded (older code paths). The routing-policy bridge
// uses it to look up per-app policy rules so a script can
// branch on ctx.app for direct dials just as it does for
// overlay dials.
//
// relayHop is true when remotePK is the relay of DialThroughRelay
// rather than the destination, so the stream is not a direct path.
//
// Lives as a func type rather than an interface so the transport
// package doesn't take a dependency on the router/policy package
// — the visor wires this with a closure that bridges into the
// existing routing-policy stack.
type DirectDialHookFn func(remotePK cipher.PubKey, transportKind, appName string, relayHop bool) error

// SetDirectDialHook attaches a hook fired before every Dial.
// Returning an error from the hook causes Dial to fail with that
// error — useful for vpn-killswitch-style policies that want to
// refuse direct dials over the wrong transport kind. Goroutine-
// safe; the hook itself must be thread-safe.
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

// Dial opens a virtual stream to a remote PK over an existing
// transport. appName is the originating app's name; pass "" when
// not known. The hook receives appName so per-app policies can
// branch correctly on the direct-dial path.
func (m *VStreamMux) Dial(remotePK cipher.PubKey, appName string) (*VStream, error) {
	// Find a non-DMSG transport to this peer. DMSG transports use their
	// own stream multiplexing and don't support route ID 0 packets.
	//
	// Pick the MOST PREFERRED one rather than whichever the walk yields
	// first. This used to stop at the first match, so when a peer had
	// several transports the one carrying every direct session was decided
	// by map iteration order: a visor holding both stcpr and webrtc to an
	// exit ran its proxy over webrtc — seventh in the default preference,
	// and the worst of the two — while the stcpr sat unused. types
	// .TypePreference reads the same order the router applies, which the
	// visor sets from routing.transport_preference at init, so the direct
	// path and the routed path now agree on what "best" means.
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

	// Routing-policy hook: give the operator's script a chance to
	// refuse the direct dial (e.g. vpn-killswitch refusing
	// sudph-only on a busy uplink). Hook errors are propagated as
	// the Dial error.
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

// DialByTransportID opens a virtual stream to remotePK pinned to a
// specific transport (looked up by ID). Use this when the caller
// has a specific transport in mind — e.g. ping-tree measuring the
// latency of *that exact* transport rather than "any direct
// transport to the peer." Same DMSG-exclusion + closed-transport
// rules as Dial; returns an error when no matching transport
// exists or the matching one isn't currently usable.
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

// DialOnTransportAs is DialOnTransport, recording which app the stream
// belongs to so StreamInfo can report it. Dial and DialByTransportID carry
// the caller's app name here; DialOnTransport keeps the unattributed form
// for internal users (setup-RPC, ping-tree) that are not an app.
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

	// Established relay leg? Splice DATA/FIN straight through to the paired
	// leg on the other transport. Checked before local handling; a relayed
	// stream is never a local endpoint on this node.
	inKey := relayKey{tp: mt.Entry.ID, streamID: streamID}
	if peer, ok := m.lookupRelayLeg(inKey); ok {
		if flags&VStreamFlagFin != 0 {
			m.teardownRelayLeg(inKey, peer)
			m.forwardRelayFrame(peer, VStreamFlagFin, nil) //nolint:errcheck,gosec
			return
		}
		if err := m.forwardRelayFrame(peer, VStreamFlagData, data); err != nil && m.teardownRelayLeg(inKey, peer) {
			// The stream has a hole now, so both ends have to learn that it is over.
			m.forwardRelayFrame(peer, VStreamFlagFin, nil)  //nolint:errcheck,gosec
			m.forwardRelayFrame(inKey, VStreamFlagFin, nil) //nolint:errcheck,gosec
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
		// Snapshot the streams under the lock, then close them WITHOUT
		// holding it: VStream.Close re-acquires streamsMu (to delete
		// itself from the map), so closing while holding the lock here
		// self-deadlocks on the non-reentrant mutex.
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
	// appName attributes this stream to the app that opened it, so a
	// direct (0-hop) session is reportable. Without it a proxy taking the
	// AppDirectMux shortcut is invisible to every status surface: they all
	// render route groups, and the shortcut deliberately builds none.
	appName  string
	openedAt time.Time
	// sentBytes/recvBytes are this stream's payload counters, the direct
	// path's answer to a route group's per-leg totals.
	// Typed atomics: see the note on VStreamMux's counters — a bare int64 here
	// lands at offset 36 behind id+appName+openedAt on a 32-bit build, and the
	// first Write panics the visor.
	sentBytes atomic.Int64
	recvBytes atomic.Int64
	remotePK  cipher.PubKey
	tpID      uuid.UUID
	rq        frameQueue
	readLeft  []byte // leftover from partial read
	closed    chan struct{}
	once      sync.Once
	mux       *VStreamMux
	// e2e is set on a relayed stream once its Noise handshake is done.
	e2e *noise.ReadWriter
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
		case <-s.closed:
			// A peer's FIN closes the stream the moment it arrives, but every
			// frame the peer wrote before it has already been queued — frames
			// are delivered in order, and deliver blocks until each is. Hand
			// those over before the EOF, or a request answered and hung up on
			// reads as a bare EOF.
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

// vstreamMaxData is the most payload one DATA frame carries: the transport
// packet size field is 16 bits and the frame header takes VStreamHeaderSize
// of it.
const vstreamMaxData = math.MaxUint16 - VStreamHeaderSize

// Write implements io.Writer, segmenting p into frames of at most
// vstreamMaxData bytes. Before this the whole of p went into ONE packet whose
// 16-bit size field silently truncated (uint16(len)), so a yamux frame or RPC
// reply over 64 KiB was written in full but declared short — the receiver
// parsed the excess as packet headers ("unknown packet type: Unknown(112)"
// with ASCII payload bytes as the type) and the session on top died with
// "invalid protocol version".
func (s *VStream) Write(p []byte) (int, error) {
	if s.e2e != nil {
		return s.e2e.Write(p)
	}
	return s.writeRaw(p)
}

func (s *VStream) writeRaw(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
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

// closeSilently is Close without the FIN, for when the transport the FIN would
// ride is the thing that went away. It shares Close's sync.Once, so a stream
// closed either way is closed exactly once and the reader gets its EOF.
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
	// ReadBufMaxLen is the deepest queue across the live streams right now.
	// A queue that sits near ReadBufCap is the reader — not the network —
	// setting the pace: deliver() blocks the transport's read loop once it
	// fills, and after vstreamStallTimeout it gives the stream up
	// (StalledStreams). Sustained depth on a download is the signal that the
	// receive chain, not the path, is the bottleneck.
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

// Stats snapshots the mux counters. FramesUnknownStream climbing on a healthy
// link means frames are arriving for streams this side does not have: the
// peer's transport lost a handler (see Manager.applyHandlers) or ids collided.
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

// VStreamInfo describes one live direct (0-hop) stream: which app opened it,
// which peer it reaches, and over which transport.
//
// This is the direct path's counterpart to a route group's MuxInfo. A dial that
// takes the AppDirectMux shortcut builds no route group by design, so every
// surface that reports "the route" — `proxy status`, `proxy tree`, the
// status.skysocks page — had nothing to show for a working session and said
// "(no active route group)". The path is perfectly well defined; it just was
// not being described.
type VStreamInfo struct {
	AppName   string        `json:"app_name,omitempty"`
	RemotePK  cipher.PubKey `json:"remote_pk"`
	TpID      uuid.UUID     `json:"transport_id"`
	StreamID  uint64        `json:"stream_id"`
	SentBytes uint64        `json:"sent_bytes"`
	RecvBytes uint64        `json:"recv_bytes"`
	UptimeMS  int64         `json:"uptime_ms"`
	// ReadBufLen/ReadBufCap are this stream's inbound frame queue: how many
	// frames the transport read loop has handed over that the reader has not
	// taken yet, out of vstreamReadBuf. Len near Cap means the reader is the
	// bottleneck — deliver() is back-pressuring the whole transport's read
	// loop, and at vstreamStallTimeout the stream is given up.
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

// nonNegativeCount converts a monotonic counter to uint64. The counters only
// ever increase, so the clamp never fires; it is here so the conversion is
// provably safe rather than assumed, and so callers need no cast of their own.
func nonNegativeCount(n int64) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}

// Direct reports whether the stream arrived over a transport to its own remote
// peer. A relayed stream arrives over the relay's transport, which splices its
// bytes between two legs, and is encrypted end to end by its own Noise session.
func (s *VStream) Direct() bool {
	if s.mux == nil || s.mux.tm == nil {
		return false
	}
	tp := s.mux.tm.Transport(s.tpID)
	return tp != nil && tp.Remote() == s.remotePK
}
