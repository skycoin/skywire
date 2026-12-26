// Package dmsg pkg/dmsg/dmsg/session_common.go c1-net-dmsg
package dmsg

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0magnet/yamux"
	"github.com/chen3feng/safecast"
	"github.com/xtaci/smux"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
)

// SessionCommon contains the common fields and methods used by a session, whether it be it from the client or server
// perspective.
type SessionCommon struct {
	entity *EntityCommon // back reference
	rPK    cipher.PubKey // remote pk
	peer   atomic.Bool   // true if this session is with a peer server

	// filing, when set, keeps an accepted session out of the map until its first stream shows
	// peer or client (Server.fileSession).
	filing *sessionFiling

	// carrier is how the session was dialed (empty when accepted), so a wss bootstrap can
	// converge to WebTransport.
	carrier string

	// carrierAddr is the endpoint the carrier dialed (URL for ws and wt), empty when accepted.
	// It tells ws from wss.
	carrierAddr string

	// wtCapable marks a server advertising WebTransport. Only then may its wss be dropped, else
	// it just re-dials wss.
	wtCapable bool

	// relayInbound marks a session a client accepted via AcceptRelaySession, so its bridges use
	// relay slots. Never set on servers.
	relayInbound bool

	// relayLocal marks an attach this host made (socket, loopback, pipe). It is not charged to
	// the relay budget, which bounds others' traffic.
	relayLocal bool

	netConn net.Conn // underlying net.Conn (TCP connection to the dmsg server)
	// ys      *yamux.Session
	// ss      *smux.Session
	sm  SessionManager
	ns  *noise.Noise
	nw  *noise.NonceWindow
	rMx sync.Mutex
	wMx sync.Mutex

	// lastPingNs is the last round-trip in ns, used for dial sorting. 0 means unmeasured.
	lastPingNs atomic.Int64

	// pingFails is the consecutive ping failure count, shown in `visor state`.
	pingFails atomic.Int32

	// lastReadNs is when a stream last read bytes (0 never), used by ReadSince. atomic.Int64
	// guarantees the alignment armv7 needs.
	lastReadNs atomic.Int64

	// reaped is set by the idle reaper before closing, so the exit path does not re-dial the
	// trimmed server.
	reaped atomic.Bool

	log logging.FieldLogger
}

// SessionManager holds exactly one of yamux, smux or quic. QUIC streams are the dmsg streams
// and it also carries datagrams (#2607).
type SessionManager struct {
	mutx  sync.RWMutex
	yamux *yamux.Session
	smux  *smux.Session
	quic  quicConn
	addr  net.Addr
}

// NumStreams returns the open mux streams, or -1 if unknown (quic, no mux), which the reaper
// treats as busy.
func (sm *SessionManager) NumStreams() int {
	sm.mutx.RLock()
	defer sm.mutx.RUnlock()
	switch {
	case sm.yamux != nil:
		return sm.yamux.NumStreams()
	case sm.smux != nil:
		return sm.smux.NumStreams()
	default:
		return -1
	}
}

// NumStreams reports the number of open mux streams on this session (0 = idle;
// -1 = unmeasurable, treated as busy). Used by the idle-session reaper.
func (sc *SessionCommon) NumStreams() int { return sc.sm.NumStreams() }

// markReaped flags this session as deliberately closed by the idle-session
// reaper, so its serve goroutine does not report the server as lost.
func (sc *SessionCommon) markReaped() { sc.reaped.Store(true) }

// wasReaped reports whether the idle-session reaper closed this session.
func (sc *SessionCommon) wasReaped() bool { return sc != nil && sc.reaped.Load() }

// GetConn returns underlying TCP `net.Conn`.
func (sc *SessionCommon) GetConn() net.Conn {
	return sc.netConn
}

// GetDecNonce returns value of DecNonce of underlying `*noise.Noise`, or 0
// when there is no noise state to read (see NonceValues).
func (sc *SessionCommon) GetDecNonce() uint64 {
	if sc == nil {
		return 0
	}
	sc.rMx.Lock()
	defer sc.rMx.Unlock()
	if sc.ns == nil {
		return 0
	}
	return sc.ns.GetDecNonce()
}

// GetEncNonce returns value of EncNonce of underlying `*noise.Noise`, or 0
// when there is no noise state to read (see NonceValues).
func (sc *SessionCommon) GetEncNonce() uint64 {
	if sc == nil {
		return 0
	}
	sc.wMx.Lock()
	defer sc.wMx.Unlock()
	if sc.ns == nil {
		return 0
	}
	return sc.ns.GetEncNonce()
}

// NonceValues returns both nonces under lock, with ok false when unreadable, so callers do
// not mistake that for nonce 0 and underflow.
func (sc *SessionCommon) NonceValues() (dec, enc uint64, ok bool) {
	if sc == nil {
		return 0, 0, false
	}
	sc.rMx.Lock()
	sc.wMx.Lock()
	defer sc.wMx.Unlock()
	defer sc.rMx.Unlock()
	if sc.ns == nil {
		return 0, 0, false
	}
	return sc.ns.GetDecNonce(), sc.ns.GetEncNonce(), true
}

func (sc *SessionCommon) initClient(entity *EntityCommon, conn net.Conn, rPK cipher.PubKey) error {
	ns, err := noise.New(noise.HandshakeXK, noise.Config{
		LocalPK:   entity.pk,
		LocalSK:   entity.sk,
		RemotePK:  rPK,
		Initiator: true,
	})
	if err != nil {
		return err
	}

	rw := noise.NewReadWriter(conn, ns)
	if err := rw.Handshake(HandshakeTimeout); err != nil {
		return err
	}
	if rw.Buffered() > 0 {
		return ErrSessionHandshakeExtraBytes
	}
	sc.entity = entity
	sc.rPK = rPK
	sc.netConn = conn
	sc.ns = ns
	sc.nw = noise.NewNonceWindow()
	sc.log = entity.log.WithField("session", ns.RemoteStatic())
	return nil
}

func (sc *SessionCommon) initServer(entity *EntityCommon, conn net.Conn) error {
	ns, err := noise.New(noise.HandshakeXK, noise.Config{
		LocalPK:   entity.pk,
		LocalSK:   entity.sk,
		Initiator: false,
	})
	if err != nil {
		return err
	}

	rw := noise.NewReadWriter(conn, ns)
	if err := rw.Handshake(HandshakeTimeout); err != nil {
		return err
	}
	if early := rw.Unread(); len(early) > 0 {
		// Keep frames sent behind the final handshake message for the mux, such as a peer's
		// announcement.
		conn = &prefixedConn{Conn: conn, r: io.MultiReader(bytes.NewReader(early), conn)}
	}

	sc.entity = entity
	sc.rPK = ns.RemoteStatic()
	sc.netConn = conn
	sc.ns = ns
	sc.nw = noise.NewNonceWindow()
	sc.log = entity.log.WithField("session", ns.RemoteStatic())
	return nil
}

// ErrDatagramsUnsupported is returned by the session datagram API for non-QUIC
// sessions (TCP+yamux/smux carries reliable streams only).
var ErrDatagramsUnsupported = errors.New("dmsg: session does not support datagrams (not a QUIC session)")

// SupportsDatagrams reports whether this session can carry unreliable datagrams
// — true only for QUIC sessions (#2607 dmsg-over-QUIC).
func (sc *SessionCommon) SupportsDatagrams() bool {
	sc.sm.mutx.RLock()
	defer sc.sm.mutx.RUnlock()
	return sc.sm.quic != nil
}

// WriteDatagram sends an unreliable QUIC datagram (RFC 9221). It returns
// ErrDatagramsUnsupported on other sessions.
func (sc *SessionCommon) WriteDatagram(b []byte) error {
	sc.sm.mutx.RLock()
	qc := sc.sm.quic
	sc.sm.mutx.RUnlock()
	if qc == nil {
		return ErrDatagramsUnsupported
	}
	return qc.SendDatagram(b)
}

// ReadDatagram receives an unreliable datagram from the session's QUIC
// connection. Returns ErrDatagramsUnsupported on non-QUIC sessions.
func (sc *SessionCommon) ReadDatagram(ctx context.Context) ([]byte, error) {
	sc.sm.mutx.RLock()
	qc := sc.sm.quic
	sc.sm.mutx.RUnlock()
	if qc == nil {
		return nil, ErrDatagramsUnsupported
	}
	return qc.ReceiveDatagram(ctx)
}

// initQUIC (the QUIC session setup) lives in quic_native.go (//go:build
// !tinygo) — it constructs the quic-go-typed quicAddrConn / quicConnWrap.

// writeEncryptedGob encrypts with noise and prefixed with uint16 (2 additional bytes).
func (sc *SessionCommon) writeObject(w io.Writer, obj SignedObject) error {
	sc.wMx.Lock()
	// QUIC skips per-object Noise since TLS already encrypts, and objects stay signed.
	var p []byte
	if sc.ns == nil {
		p = append([]byte(nil), obj...)
	} else {
		p = sc.ns.EncryptUnsafe(obj)
	}
	sc.wMx.Unlock()
	p = append(make([]byte, 2), p...)
	lps2, ok := safecast.To[uint16](len(p) - 2)
	if ok {
		binary.BigEndian.PutUint16(p, lps2)
		_, err := w.Write(p)
		return err
	}
	return fmt.Errorf("writeObject failed cast to uint16")
}

func (sc *SessionCommon) readObject(r io.Reader) (SignedObject, error) {
	lb := make([]byte, 2)
	if _, err := io.ReadFull(r, lb); err != nil {
		return nil, err
	}
	pb := make([]byte, binary.BigEndian.Uint16(lb))
	if _, err := io.ReadFull(r, pb); err != nil {
		return nil, err
	}

	// QUIC sessions (sc.ns == nil) read the signed object straight off the
	// already-encrypted QUIC stream — no Noise decrypt, no nonce window.
	if sc.ns == nil {
		return SignedObject(pb), nil
	}

	sc.rMx.Lock()
	if sc.nw == nil {
		sc.rMx.Unlock()
		return nil, ErrSessionClosed
	}
	obj, err := sc.ns.DecryptWithNonceWindow(sc.nw, pb)
	sc.rMx.Unlock()

	return obj, err
}

func (sc *SessionCommon) localSK() cipher.SecKey { return sc.entity.sk }

// LocalPK returns the local public key of the session.
func (sc *SessionCommon) LocalPK() cipher.PubKey { return sc.entity.pk }

// RemotePK returns the remote public key of the session.
func (sc *SessionCommon) RemotePK() cipher.PubKey { return sc.rPK }

// Carrier returns how this session was dialed, empty when accepted. Protocol also tells ws
// from wss.
func (sc *SessionCommon) Carrier() string { return sc.carrier }

// CarrierAddr reports the endpoint this session's carrier dialed. Empty for
// accepted (server-side) sessions.
func (sc *SessionCommon) CarrierAddr() string { return sc.carrierAddr }

// Protocol renders a human-readable label for the protocol this session used
// to reach its dmsg server, distinguishing plain ws:// from secured wss://.
func (sc *SessionCommon) Protocol() string { return ProtocolLabel(sc.carrier, sc.carrierAddr) }

// LocalTCPAddr returns the local address of the underlying TCP connection.
func (sc *SessionCommon) LocalTCPAddr() net.Addr { return sc.netConn.LocalAddr() }

// RemoteTCPAddr returns the remote address of the underlying TCP connection.
func (sc *SessionCommon) RemoteTCPAddr() net.Addr { return sc.netConn.RemoteAddr() }

// pingMarker is a zero-length prefix that real traffic never has, used to ping over streams.
var pingMarker = []byte{0x00, 0x00}

// Ping obtains the round trip latency of the session.
func (sc *SessionCommon) Ping() (time.Duration, error) {
	// Release the lock before the round-trip, or Close and ForceReconnect block up to 18s. A
	// concurrent close just fails the ping.
	sc.sm.mutx.RLock()
	yamuxSes := sc.sm.yamux
	smuxSes := sc.sm.smux
	quicSes := sc.sm.quic
	sc.sm.mutx.RUnlock()
	switch {
	case yamuxSes != nil:
		return measuredRTT(sc.yamuxPing(yamuxSes))
	case smuxSes != nil:
		return measuredRTT(sc.smuxPing(smuxSes))
	case quicSes != nil:
		return measuredRTT(sc.quicPing(quicSes))
	}
	return 0, fmt.Errorf("no mux session available for ping")
}

// minMeasuredRTT floors a successful ping, since 0 means never measured and coarse clocks
// can read 0.
const minMeasuredRTT = time.Microsecond

func measuredRTT(rtt time.Duration, err error) (time.Duration, error) {
	if err == nil && rtt < minMeasuredRTT {
		rtt = minMeasuredRTT
	}
	return rtt, err
}

// sessionPingTimeout is long enough that loaded live sessions are not killed. The ping opens
// a real stream, as yamux.Ping misses zombie sessions.
const sessionPingTimeout = 18 * time.Second

func (sc *SessionCommon) yamuxPing(yamuxSes *yamux.Session) (time.Duration, error) {
	str, err := yamuxSes.OpenStream()
	if err != nil {
		return 0, fmt.Errorf("yamux ping: open stream: %w", err)
	}
	defer str.Close() //nolint:errcheck

	if err := str.SetDeadline(time.Now().Add(sessionPingTimeout)); err != nil {
		return 0, fmt.Errorf("yamux ping: set deadline: %w", err)
	}

	start := time.Now()
	if _, err := str.Write(pingMarker); err != nil {
		return 0, fmt.Errorf("yamux ping: write: %w", err)
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(str, resp); err != nil {
		return 0, fmt.Errorf("yamux ping: read: %w", err)
	}
	return time.Since(start), nil
}

// smuxPing implements ping over smux by opening a temporary stream,
// writing a ping marker, and waiting for the echo.
func (sc *SessionCommon) smuxPing(smuxSes *smux.Session) (time.Duration, error) {
	str, err := smuxSes.OpenStream()
	if err != nil {
		return 0, fmt.Errorf("smux ping: open stream: %w", err)
	}
	defer str.Close() //nolint:errcheck

	if err := str.SetDeadline(time.Now().Add(sessionPingTimeout)); err != nil {
		return 0, fmt.Errorf("smux ping: set deadline: %w", err)
	}

	start := time.Now()
	if _, err := str.Write(pingMarker); err != nil {
		return 0, fmt.Errorf("smux ping: write: %w", err)
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(str, resp); err != nil {
		return 0, fmt.Errorf("smux ping: read: %w", err)
	}
	return time.Since(start), nil
}

// quicPing opens a stream and round-trips the marker, or every QUIC session fails ping and is
// closed.
func (sc *SessionCommon) quicPing(quicSes quicConn) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sessionPingTimeout)
	defer cancel()

	str, err := quicSes.OpenStreamSync(ctx)
	if err != nil {
		return 0, fmt.Errorf("quic ping: open stream: %w", err)
	}
	defer str.Close() //nolint:errcheck

	if err := str.SetDeadline(time.Now().Add(sessionPingTimeout)); err != nil {
		return 0, fmt.Errorf("quic ping: set deadline: %w", err)
	}

	start := time.Now()
	if _, err := str.Write(pingMarker); err != nil {
		return 0, fmt.Errorf("quic ping: write: %w", err)
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(str, resp); err != nil {
		return 0, fmt.Errorf("quic ping: read: %w", err)
	}
	return time.Since(start), nil
}

// PingFails returns the consecutive ping failure count of this session.
func (sc *SessionCommon) PingFails() int { return int(sc.pingFails.Load()) }

// markRead records that a stream on this session just read bytes. Called from
// Stream.Read on every successful read, so it must stay a single store.
func (sc *SessionCommon) markRead() {
	if sc == nil {
		return
	}
	sc.lastReadNs.Store(time.Now().UnixNano())
}

// ReadSince reports whether any stream read bytes since t, proof the server relays. False
// only means no evidence.
func (sc *SessionCommon) ReadSince(t time.Time) bool {
	if sc == nil {
		return false
	}
	ns := sc.lastReadNs.Load()
	return ns != 0 && ns > t.UnixNano()
}

func (sc *SessionCommon) LastPing() time.Duration {
	return time.Duration(sc.lastPingNs.Load())
}

// SetLastPing records a latency measurement.
func (sc *SessionCommon) SetLastPing(d time.Duration) {
	sc.lastPingNs.Store(int64(d))
}

// Close closes the session.
func (sc *SessionCommon) Close() error {
	if sc == nil {
		return nil
	}
	var err error
	sc.sm.mutx.Lock()
	switch {
	case sc.sm.smux != nil:
		err = sc.sm.smux.Close()
	case sc.sm.yamux != nil:
		err = sc.sm.yamux.Close()
	case sc.sm.quic != nil:
		err = sc.sm.quic.CloseWithError(0, "session closed")
	}
	sc.sm.mutx.Unlock()
	sc.rMx.Lock()
	sc.nw = nil
	sc.rMx.Unlock()
	return err
}

// prefixedConn is a net.Conn whose reads first drain bytes that arrived
// during the noise handshake but belong to the session (see initServer).
type prefixedConn struct {
	net.Conn
	r io.Reader
}

func (c *prefixedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// filingKind is what an accepted session's first stream showed it to be.
type filingKind int

const (
	filedAsBefore filingKind = iota // filed the way every session always was
	filedClient                     // a client running on a server's key
	notFiled                        // a peer link, kept only as a peer, or a session that ended first
)

// sessionFiling decides once how an accepted session is filed.
type sessionFiling struct {
	once sync.Once
	file func(filingKind)
}

// settleFiling files the session the first time it is called and blocks
// concurrent callers until that is done.
func (sc *SessionCommon) settleFiling(kind filingKind) {
	if f := sc.filing; f != nil {
		f.once.Do(func() { f.file(kind) })
	}
}
