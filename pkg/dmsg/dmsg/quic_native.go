// Package dmsg pkg/dmsg/dmsg/quic_native.go c1-net-dmsg
//
// All quic-go-dependent code for dmsg-over-QUIC (#2607) lives here, behind the
// //go:build !tinygo tag, because quic-go does not compile under TinyGo. The
// session core (session_common.go / stream.go / server_session.go / …) refers
// to QUIC only through the quicConn / quicStream interfaces (quic_iface.go); the
// concrete *quic.Conn / *quic.Stream adapters, the QUIC session constructors,
// and the client dial + server listen paths are all here. See
// docs/design/tinygo-dmsg-client.md.
package dmsg

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/skyquic"
)

// --- quic-go → quicConn/quicStream adapters ---

// quicConnWrap adapts *quic.Conn to the quicConn interface. SendDatagram and
// ReceiveDatagram are promoted from the embedded *quic.Conn; OpenStreamSync /
// AcceptStream / CloseWithError are shadowed to drop the quic-go types from
// their signatures.
type quicConnWrap struct{ *quic.Conn }

func (c quicConnWrap) OpenStreamSync(ctx context.Context) (quicStream, error) {
	s, err := c.Conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	return quicStreamWrap{s}, nil
}

func (c quicConnWrap) AcceptStream(ctx context.Context) (quicStream, error) {
	s, err := c.Conn.AcceptStream(ctx)
	if err != nil {
		return nil, err
	}
	// The listener shares its config with WebTransport, which needs
	// RequireStreamCreditRelease. Release at once to keep the default credit.
	s.ReleaseStreamCredit()
	return quicStreamWrap{s}, nil
}

func (c quicConnWrap) CloseWithError(code uint64, msg string) error {
	return c.Conn.CloseWithError(quic.ApplicationErrorCode(code), msg)
}

// quicStreamWrap adapts *quic.Stream to the quicStream interface. Read / Write /
// Close / SetReadDeadline / SetWriteDeadline (muxStreamConn) are promoted from
// the embedded *quic.Stream.
type quicStreamWrap struct{ *quic.Stream }

func (s quicStreamWrap) quicStreamID() uint32 { return uint32(s.Stream.StreamID()) } //nolint:gosec // id for logging only

// Close ends both directions. quic.Stream.Close ends only the send side, and a
// stream frees its slot under the peer's stream limit only once both are done.
func (s quicStreamWrap) Close() error {
	err := s.Stream.Close()
	go s.drain()
	return err
}

// drain reads to the peer's FIN so the stream ends cleanly, and gives up after
// quicStreamDrainTimeout so a peer that never closes still frees the slot.
func (s quicStreamWrap) drain() {
	_ = s.Stream.SetReadDeadline(time.Now().Add(quicStreamDrainTimeout)) //nolint:errcheck
	_, _ = io.Copy(io.Discard, s.Stream)                                 //nolint:errcheck
	s.Stream.CancelRead(0)
}

// quicAddrConn adapts a *quic.Conn to net.Conn for the addr-only accessors
// (LocalTCPAddr/RemoteTCPAddr/SrcConn) on a QUIC session. The session never
// reads/writes it directly — QUIC data flows over QUIC streams — so Read/Write
// are inert stubs.
type quicAddrConn struct{ qc *quic.Conn }

func (c quicAddrConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c quicAddrConn) Write([]byte) (int, error)        { return 0, io.ErrClosedPipe }
func (c quicAddrConn) Close() error                     { return c.qc.CloseWithError(0, "") }
func (c quicAddrConn) LocalAddr() net.Addr              { return c.qc.LocalAddr() }
func (c quicAddrConn) RemoteAddr() net.Addr             { return c.qc.RemoteAddr() }
func (c quicAddrConn) SetDeadline(time.Time) error      { return nil }
func (c quicAddrConn) SetReadDeadline(time.Time) error  { return nil }
func (c quicAddrConn) SetWriteDeadline(time.Time) error { return nil }

// initQUIC sets up a session (client or server) over a QUIC connection — no
// Noise handshake. The PK-bound QUIC TLS (pkg/skyquic, option A) already
// authenticated the peer's skywire PK and encrypts the client↔server hop;
// dmsg streams ARE QUIC streams. rPK is the peer PK: the dialer knows it up
// front; the server learns it from the verified QUIC TLS certificate.
func (sc *SessionCommon) initQUIC(entity *EntityCommon, qc *quic.Conn, rPK cipher.PubKey) {
	sc.entity = entity
	sc.rPK = rPK
	sc.netConn = quicAddrConn{qc: qc}
	sc.sm.quic = quicConnWrap{qc}
	sc.sm.addr = qc.RemoteAddr()
	sc.ns = nil
	sc.nw = nil
	sc.log = entity.log.WithField("session", rPK)
}

// makeClientSessionQUIC builds a client session over an already-handshaked QUIC
// connection (#2607). No Noise handshake — initQUIC just records the conn; the
// QUIC TLS already authenticated rPK and encrypts the hop.
func makeClientSessionQUIC(entity *EntityCommon, porter *netutil.Porter, qc *quic.Conn, rPK cipher.PubKey) ClientSession {
	var cSes ClientSession
	cSes.SessionCommon = new(SessionCommon)
	cSes.SessionCommon.initQUIC(entity, qc, rPK)
	cSes.porter = porter
	return cSes
}

// makeServerSessionQUIC builds a server session over an already-handshaked QUIC
// connection (#2607). No Noise handshake — the QUIC TLS authenticated rPK
// (learned from the peer's certificate) and encrypts the hop.
func makeServerSessionQUIC(m metrics.Metrics, entity *EntityCommon, qc *quic.Conn, rPK cipher.PubKey) *ServerSession {
	var sSes ServerSession
	sSes.SessionCommon = new(SessionCommon)
	sSes.SessionCommon.initQUIC(entity, qc, rPK)
	sSes.m = m
	return &sSes
}

// dialSessionQUIC dials a dmsg server's QUIC endpoint (Server.AddressUDP). The
// PK-bound QUIC TLS (pkg/skyquic, option A) authenticates the server's skywire
// PK and encrypts the hop; the session runs over native QUIC streams with no
// Noise handshake. EnableDatagrams so the session can later expose an unreliable
// datagram channel.
func (ce *Client) dialSessionQUIC(ctx context.Context, entry *disc.Entry) (ClientSession, error) {
	udpAddr, err := net.ResolveUDPAddr("udp", entry.Server.AddressUDP)
	if err != nil {
		return ClientSession{}, fmt.Errorf("quic: resolve %q: %w", entry.Server.AddressUDP, err)
	}
	udpConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return ClientSession{}, fmt.Errorf("quic: bind dial socket: %w", err)
	}
	cert, err := skyquic.NewCertificate(ce.pk, ce.sk)
	if err != nil {
		udpConn.Close() //nolint:errcheck,gosec
		return ClientSession{}, fmt.Errorf("quic: identity cert: %w", err)
	}
	rPK := entry.Static
	// Offer ONLY the dmsg ALPN: a transport-port socket with no dmsg server
	// behind it then refuses the handshake here, and the caller falls back to
	// TCP, instead of a transport acceptor holding the session 30 s and
	// closing it (see skyquic.DmsgNextProto).
	tlsConf := skyquic.TLSConfigALPN(cert, &rPK, nil, skyquic.DmsgNextProto) // pin the server PK
	qc, err := quic.Dial(ctx, udpConn, udpAddr, tlsConf, &quic.Config{
		// Receive windows: quic-go's 768 KB default connection window caps ONE
		// connection at 768 KiB/RTT = 5.1 MB/s at 150 ms; see pkg/skyquic.
		InitialStreamReceiveWindow:     skyquic.InitialStreamReceiveWindow,
		MaxStreamReceiveWindow:         skyquic.MaxStreamReceiveWindow,
		InitialConnectionReceiveWindow: skyquic.InitialConnectionReceiveWindow,
		MaxConnectionReceiveWindow:     skyquic.MaxConnectionReceiveWindow,
		EnableDatagrams:                true,
		MaxIncomingStreams:             quicMaxIncomingStreams,
		KeepAlivePeriod:                25 * time.Second,
		MaxIdleTimeout:                 60 * time.Second,
	})
	if err != nil {
		udpConn.Close() //nolint:errcheck,gosec
		return ClientSession{}, fmt.Errorf("quic: dial %s: %w", entry.Server.AddressUDP, err)
	}
	context.AfterFunc(qc.Context(), func() { udpConn.Close() }) //nolint:errcheck,gosec
	return makeClientSessionQUIC(&ce.EntityCommon, ce.porter, qc, rPK), nil
}

// ServeQUIC starts a QUIC listener for dmsg-over-QUIC (#2607) on the given UDP
// socket and advertises advertisedUDPAddr in discovery (Server.AddressUDP +
// Protocol "quic"). It runs alongside the TCP Serve: QUIC-capable clients dial
// QUIC for native stream multiplexing + a datagram channel, everyone else stays
// on TCP. Blocks until the listener errors or the server closes.
func (s *Server) ServeQUIC(udpConn net.PacketConn, advertisedUDPAddr string) error {
	cert, err := skyquic.NewCertificate(s.pk, s.sk)
	if err != nil {
		return fmt.Errorf("dmsg-quic: identity cert: %w", err)
	}
	// Server-side: accept any valid skywire PK; the peer PK is learned from
	// the verified client certificate (see quicPeerPK).
	// Accept the dmsg ALPN and, for clients built before it existed, the
	// transport ALPN they still offer.
	tlsConf := skyquic.TLSConfigALPN(cert, nil, nil, skyquic.DmsgNextProto, skyquic.NextProto)
	lis, err := quic.Listen(udpConn, tlsConf, &quic.Config{
		// Receive windows: quic-go's 768 KB default connection window caps ONE
		// connection at 768 KiB/RTT = 5.1 MB/s at 150 ms; see pkg/skyquic.
		InitialStreamReceiveWindow:     skyquic.InitialStreamReceiveWindow,
		MaxStreamReceiveWindow:         skyquic.MaxStreamReceiveWindow,
		InitialConnectionReceiveWindow: skyquic.InitialConnectionReceiveWindow,
		MaxConnectionReceiveWindow:     skyquic.MaxConnectionReceiveWindow,
		EnableDatagrams:                true,
		MaxIncomingStreams:             quicMaxIncomingStreams,
		MaxIdleTimeout:                 60 * time.Second,
		KeepAlivePeriod:                25 * time.Second,
	})
	if err != nil {
		return fmt.Errorf("dmsg-quic: listen: %w", err)
	}
	s.setAdvertisedUDPAddr(advertisedUDPAddr)
	s.log.WithField("addr_udp", advertisedUDPAddr).Info("Serving dmsg over QUIC.")
	for {
		qc, err := lis.Accept(context.Background())
		if err != nil {
			if isClosed(s.done) {
				return nil
			}
			return fmt.Errorf("dmsg-quic: accept: %w", err)
		}
		go s.handleQUICConn(qc)
	}
}

// QUICTLSConfig is the server tls.Config for dmsg-over-QUIC connections that
// another listener accepts on this server's behalf — a visor's shared QUIC
// socket, which owns the transport port and dispatches by ALPN. Only the dmsg
// ALPN: the transport ALPN older clients also offer belongs to squicr there.
func (s *Server) QUICTLSConfig() (*tls.Config, error) {
	cert, err := skyquic.NewCertificate(s.pk, s.sk)
	if err != nil {
		return nil, fmt.Errorf("dmsg-quic: identity cert: %w", err)
	}
	return skyquic.TLSConfigALPN(cert, nil, nil, skyquic.DmsgNextProto), nil
}

// ServeQUICConn serves one QUIC connection accepted by another listener (see
// QUICTLSConfig) as a dmsg session. That listener may hand the connection over
// before the handshake completes, and the peer's PK comes from its client
// certificate, so wait for it first.
func (s *Server) ServeQUICConn(qc *quic.Conn) {
	select {
	case <-qc.HandshakeComplete():
	case <-qc.Context().Done():
		return
	case <-s.done:
		qc.CloseWithError(0, "server closed") //nolint:errcheck,gosec
		return
	}
	s.handleQUICConn(qc)
}

// AdvertiseQUIC publishes addr as this server's dmsg-over-QUIC endpoint, for a
// server whose QUIC connections arrive through ServeQUICConn.
func (s *Server) AdvertiseQUIC(addr string) {
	s.setAdvertisedUDPAddr(addr)
}

// quicPeerPK returns the skywire PK the connecting client authenticated with via
// its PK-bound QUIC TLS certificate (pkg/skyquic, option A).
func quicPeerPK(qc *quic.Conn) (cipher.PubKey, error) {
	certs := qc.ConnectionState().TLS.PeerCertificates
	if len(certs) == 0 {
		return cipher.PubKey{}, errors.New("dmsg-quic: peer presented no certificate")
	}
	raw := make([][]byte, len(certs))
	for i, c := range certs {
		raw[i] = c.Raw
	}
	return skyquic.VerifyCert(raw)
}

// handleQUICConn serves an accepted QUIC connection as a dmsg server session —
// the QUIC-stream analog of handleSession (no Noise; the QUIC TLS already
// authenticated the peer PK + encrypts the hop).
func (s *Server) handleQUICConn(qc *quic.Conn) {
	defer func() {
		if r := recover(); r != nil {
			s.log.WithField("panic", r).WithField("remote_quic", qc.RemoteAddr()).
				Error("Recovered from panic in handleQUICConn, connection will be closed")
			qc.CloseWithError(0, "panic") //nolint:errcheck,gosec
		}
	}()

	log := s.log.WithField("remote_quic", qc.RemoteAddr())
	pk, err := quicPeerPK(qc)
	if err != nil {
		log.WithError(err).Warn("Failed to authenticate QUIC peer")
		qc.CloseWithError(0, "auth failed") //nolint:errcheck,gosec
		return
	}

	dSes := makeServerSessionQUIC(s.m, &s.EntityCommon, qc, pk)
	log = log.WithField("remote_pk", pk)
	if s.isPeerPK(pk) {
		dSes.peer.Store(true)
		log.Info("Started peer server session (quic).")
	} else {
		log.Info("Started session (quic).")
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		awaitDone(ctx, s.done)
		log.WithError(dSes.Close()).Info("Stopped session.")
	}()
	log.Infof("quic stream session initial for %s", pk.String())

	s.fileSession(ctx, dSes.SessionCommon)
	dSes.Serve()
	dSes.settleFiling(notFiled)

	if dSes.peer.Load() {
		s.peerSessionsMx.Lock()
		if s.peerSessions[pk] == dSes.SessionCommon {
			delete(s.peerSessions, pk)
		}
		s.peerSessionsMx.Unlock()
	}
	s.delSession(ctx, pk, dSes.SessionCommon)
	cancel()
}
