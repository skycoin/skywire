// Package dmsg pkg/dmsg/dmsg/quic_native.go c1-net-dmsg
//
// All quic-go code for dmsg-over-QUIC (#2607) lives here, tagged !tinygo. The core uses
// only the interfaces in quic_iface.go.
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

// quicConnWrap adapts *quic.Conn to quicConn, shadowing methods to hide quic-go types.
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

// quicStreamWrap adapts *quic.Stream to quicStream.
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

// quicAddrConn adapts *quic.Conn to net.Conn for address accessors only, so Read and Write
// are inert.
type quicAddrConn struct{ qc *quic.Conn }

func (c quicAddrConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c quicAddrConn) Write([]byte) (int, error)        { return 0, io.ErrClosedPipe }
func (c quicAddrConn) Close() error                     { return c.qc.CloseWithError(0, "") }
func (c quicAddrConn) LocalAddr() net.Addr              { return c.qc.LocalAddr() }
func (c quicAddrConn) RemoteAddr() net.Addr             { return c.qc.RemoteAddr() }
func (c quicAddrConn) SetDeadline(time.Time) error      { return nil }
func (c quicAddrConn) SetReadDeadline(time.Time) error  { return nil }
func (c quicAddrConn) SetWriteDeadline(time.Time) error { return nil }

// initQUIC sets up a QUIC session with no Noise, since the PK-bound TLS (pkg/skyquic)
// authenticates rPK and dmsg streams are QUIC streams.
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

// makeClientSessionQUIC builds a client session over a handshaked QUIC connection, with no
// Noise (#2607).
func makeClientSessionQUIC(entity *EntityCommon, porter *netutil.Porter, qc *quic.Conn, rPK cipher.PubKey) ClientSession {
	var cSes ClientSession
	cSes.SessionCommon = new(SessionCommon)
	cSes.SessionCommon.initQUIC(entity, qc, rPK)
	cSes.porter = porter
	return cSes
}

// makeServerSessionQUIC builds a server session over a handshaked QUIC connection, rPK
// taken from the peer's certificate (#2607).
func makeServerSessionQUIC(m metrics.Metrics, entity *EntityCommon, qc *quic.Conn, rPK cipher.PubKey) *ServerSession {
	var sSes ServerSession
	sSes.SessionCommon = new(SessionCommon)
	sSes.SessionCommon.initQUIC(entity, qc, rPK)
	sSes.m = m
	return &sSes
}

// dialSessionQUIC dials Server.AddressUDP with PK-bound TLS and no Noise, enabling
// datagrams.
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
	// Offer only the dmsg ALPN, so a socket with no dmsg server refuses at once and we fall back
	// to TCP (skyquic.DmsgNextProto).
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

// ServeQUIC serves dmsg-over-QUIC on udpConn and advertises it, alongside TCP (#2607). It
// blocks until the listener errors or the server closes.
func (s *Server) ServeQUIC(udpConn net.PacketConn, advertisedUDPAddr string) error {
	cert, err := skyquic.NewCertificate(s.pk, s.sk)
	if err != nil {
		return fmt.Errorf("dmsg-quic: identity cert: %w", err)
	}
	// Accept any skywire PK, learned from the client cert. Also accept the transport ALPN for
	// older clients.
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

// QUICTLSConfig is for another listener (a visor's shared socket) accepting on our behalf.
// Only the dmsg ALPN, since the transport ALPN is squicr's there.
func (s *Server) QUICTLSConfig() (*tls.Config, error) {
	cert, err := skyquic.NewCertificate(s.pk, s.sk)
	if err != nil {
		return nil, fmt.Errorf("dmsg-quic: identity cert: %w", err)
	}
	return skyquic.TLSConfigALPN(cert, nil, nil, skyquic.DmsgNextProto), nil
}

// ServeQUICConn serves a QUIC connection accepted elsewhere, first waiting for the handshake
// to get the peer's PK from its certificate.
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

// handleQUICConn serves an accepted QUIC connection as a server session. TLS already
// authenticated the peer.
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
