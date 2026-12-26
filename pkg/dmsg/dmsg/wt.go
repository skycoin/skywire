//go:build !(js && wasm)

// Package dmsg pkg/dmsg/dmsg/wt.go c1-net-dmsg
//
// WebTransport needs no CA, as browsers pin the cert hash. Only the server is authenticated
// by TLS, so Noise runs inside one stream. Tagged !tinygo.
package dmsg

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"

	"github.com/0magnet/yamux"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/webtransport-go"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/skyquic"
)

const wtPath = WTPath

// wtStreamConn adapts a WT stream to net.Conn so it uses the shared handleSession path.
type wtStreamConn struct {
	*webtransport.Stream
	session       *webtransport.Session
	local, remote net.Addr
}

// Close ends the whole session: it carries this one stream, and closing the
// stream alone would leave the connection open.
func (c wtStreamConn) Close() error {
	err := c.Stream.Close()
	if sErr := c.session.CloseWithError(0, ""); err == nil {
		err = sErr
	}
	return err
}

func (c wtStreamConn) LocalAddr() net.Addr  { return c.local }
func (c wtStreamConn) RemoteAddr() net.Addr { return c.remote }

// ServeWebTransport serves WT on udpConn and advertises the URL and cert hash, updating it
// as the cert rotates. It blocks until error or close.
func (s *Server) ServeWebTransport(udpConn net.PacketConn, advertisedWTURL string, cert *skyquic.RotatingWebTransportCert) error {
	mux := http.NewServeMux()
	h3 := &http3.Server{
		TLSConfig:       cert.TLSConfig(),
		Handler:         mux,
		EnableDatagrams: true, // required: WebTransport runs on HTTP/3 datagrams
		QUICConfig: &quic.Config{
			// Receive windows: quic-go's 768 KB default connection window caps ONE
			// connection at 768 KiB/RTT = 5.1 MB/s at 150 ms; see pkg/skyquic.
			InitialStreamReceiveWindow:       skyquic.InitialStreamReceiveWindow,
			MaxStreamReceiveWindow:           skyquic.MaxStreamReceiveWindow,
			InitialConnectionReceiveWindow:   skyquic.InitialConnectionReceiveWindow,
			MaxConnectionReceiveWindow:       skyquic.MaxConnectionReceiveWindow,
			EnableDatagrams:                  true,
			MaxIncomingStreams:               quicMaxIncomingStreams,
			EnableStreamResetPartialDelivery: true, // required by webtransport-go
			RequireStreamCreditRelease:       true,
		},
	}
	// Advertise WT in H3 SETTINGS, or clients reject with "server didn't enable WebTransport".
	webtransport.ConfigureHTTP3Server(h3)
	wtSrv := &webtransport.Server{
		H3:          h3,
		CheckOrigin: func(*http.Request) bool { return true }, // PK auth is in Noise, not origin
	}
	mux.HandleFunc(wtPath, func(w http.ResponseWriter, r *http.Request) {
		sess, err := wtSrv.Upgrade(w, r)
		if err != nil {
			s.log.WithError(err).Debug("dmsg-wt: upgrade failed")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.handleWTSession(sess)
	})

	cert.OnRotate(func(h, next [32]byte) { s.setAdvertisedWT(advertisedWTURL, h, next) })
	s.setAdvertisedWT(advertisedWTURL, cert.Hash(), cert.NextHash())
	go func() {
		<-s.done
		wtSrv.Close() //nolint:errcheck,gosec
	}()
	s.log.WithField("addr_wt", advertisedWTURL).Info("Serving dmsg over WebTransport.")
	serr := wtSrv.Serve(udpConn)
	if isClosed(s.done) {
		return nil
	}
	return serr
}

// handleWTSession accepts the client's first bidirectional stream and serves it
// as a normal dmsg server session (Noise + yamux over the WT stream).
func (s *Server) handleWTSession(sess *webtransport.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), HandshakeTimeout)
	defer cancel()
	str, err := sess.AcceptStream(ctx)
	if err != nil {
		s.log.WithError(err).Debug("dmsg-wt: accept stream failed")
		sess.CloseWithError(0, "no stream") //nolint:errcheck,gosec
		return
	}
	conn := wtStreamConn{Stream: str, session: sess, local: sess.LocalAddr(), remote: sess.RemoteAddr()}
	if s.SessionCount() >= s.maxSessions {
		s.log.WithField("max_sessions", s.maxSessions).
			Debug("dmsg-wt: max sessions reached, still accepting for delegated listeners.")
	}
	defer conn.Close() //nolint:errcheck
	s.handleSession(conn)
}

// dialSessionWT dials Server.AddressWT, pinning CertHashWT or CertHashWTNext instead of CA
// checks. Browsers dial in JS.
func (ce *Client) dialSessionWT(ctx context.Context, entry *disc.Entry) (ClientSession, error) {
	pins, err := skyquic.PinnedHashes(entry.Server.CertHashWT, entry.Server.CertHashWTNext)
	if err != nil {
		return ClientSession{}, fmt.Errorf("wt: %w", err)
	}
	tlsConf := &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // pinned by cert-hash below, browser serverCertificateHashes model
		NextProtos:         []string{skyquic.WebTransportNextProto},
		// No session resumption, which would skip the cert-hash pin (gosec G123).
		ClientSessionCache:     nil,
		SessionTicketsDisabled: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("wt: server presented no certificate")
			}
			if !skyquic.MatchesPinned(rawCerts[0], pins) {
				return fmt.Errorf("wt: server cert hash mismatch")
			}
			return nil
		},
	}
	d := &webtransport.Transport{
		TLSClientConfig: tlsConf,
		QUICConfig: &quic.Config{
			// Receive windows: quic-go's 768 KB default connection window caps ONE
			// connection at 768 KiB/RTT = 5.1 MB/s at 150 ms; see pkg/skyquic.
			InitialStreamReceiveWindow:       skyquic.InitialStreamReceiveWindow,
			MaxStreamReceiveWindow:           skyquic.MaxStreamReceiveWindow,
			InitialConnectionReceiveWindow:   skyquic.InitialConnectionReceiveWindow,
			MaxConnectionReceiveWindow:       skyquic.MaxConnectionReceiveWindow,
			EnableDatagrams:                  true,
			MaxIncomingStreams:               quicMaxIncomingStreams,
			EnableStreamResetPartialDelivery: true, // required by webtransport-go
			RequireStreamCreditRelease:       true,
		},
	}
	_, sess, err := d.Dial(ctx, entry.Server.AddressWT, nil)
	if err != nil {
		return ClientSession{}, fmt.Errorf("wt: dial %q: %w", entry.Server.AddressWT, err)
	}
	str, err := sess.OpenStreamSync(ctx)
	if err != nil {
		sess.CloseWithError(0, "open stream") //nolint:errcheck,gosec
		return ClientSession{}, fmt.Errorf("wt: open stream: %w", err)
	}
	conn := wtStreamConn{Stream: str, session: sess, local: sess.LocalAddr(), remote: sess.RemoteAddr()}

	dSes, err := makeClientSession(&ce.EntityCommon, ce.porter, conn, entry.Static)
	if err != nil {
		sess.CloseWithError(0, "session") //nolint:errcheck,gosec
		return ClientSession{}, err
	}
	dSes.sm.yamux, err = yamux.Client(conn, YamuxConfig())
	if err != nil {
		sess.CloseWithError(0, "yamux") //nolint:errcheck,gosec
		return ClientSession{}, err
	}
	ce.log.Infof("wt stream session initial for %s", dSes.RemotePK().String())
	return dSes, nil
}

// ServeWTSession serves a session another HTTP/3 server accepted, such as a visor's shared
// socket.
func (s *Server) ServeWTSession(sess *webtransport.Session) {
	s.handleWTSession(sess)
}
