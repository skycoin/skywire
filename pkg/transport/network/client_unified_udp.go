// Package network pkg/transport/network/client_unified_udp.go c2-net-transport
//
// The unified transport port, UDP side. One socket carries QUIC and sudph, only when
// transport_port is set (docs/design/transport-port-unification.md).
package network

import (
	"crypto/tls"
	"fmt"
	"net"

	"github.com/quic-go/quic-go"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyquic"
)

// EnableUnifiedUDP binds the master UDP socket (port 0 is a no-op). Call once before
// MakeClient, and close with CloseUnifiedUDP.
func (f *ClientFactory) EnableUnifiedUDP(port int) error {
	if port == 0 {
		return nil
	}
	conn, err := f.sockets().ListenPacket("udp", fmt.Sprintf(":%d", port))
	if err != nil {
		return fmt.Errorf("unified transport port %d: %w", port, err)
	}
	// quic-go can't set the receive buffer on a demuxConn (not a *net.UDPConn), so
	// set it once on the master socket (best-effort; quic-go's recommended size).
	if uc, ok := conn.(*net.UDPConn); ok {
		_ = uc.SetReadBuffer(7 << 20) //nolint:errcheck
	}
	d := newUDPDemux(conn)
	f.udpDemux = d
	// One QUIC mux lets squicr and WebTransport share this socket by ALPN. It listens lazily.
	var log *logging.Logger
	if f.MLogger != nil {
		log = f.MLogger.PackageLogger("shared_quic")
	} else {
		log = logging.MustGetLogger("shared_quic")
	}
	f.sharedQUIC = newSharedQUICMux(d.Conn(protoQUIC), log)
	return nil
}

// dmsgQUICServer is the part of a dmsg server (pkg/dmsg/dmsg.Server) that
// serves QUIC connections accepted here.
type dmsgQUICServer interface {
	QUICTLSConfig() (*tls.Config, error)
	ServeQUICConn(*quic.Conn)
}

// SetDmsgQUICServer serves a folded dmsg server's QUIC on the transport port, which else
// refuses dmsg. Returns the local address, or nil without unified UDP.
func (f *ClientFactory) SetDmsgQUICServer(srv any) (net.Addr, error) {
	m, ok := f.sharedQUIC.(*sharedQUICMux)
	if !ok || m == nil {
		return nil, nil
	}
	s, ok := srv.(dmsgQUICServer)
	if !ok {
		return nil, fmt.Errorf("dmsg quic: %T does not serve QUIC connections", srv)
	}
	tlsConf, err := s.QUICTLSConfig()
	if err != nil {
		return nil, err
	}
	if err := m.register(skyquic.DmsgNextProto, tlsConf, s.ServeQUICConn); err != nil {
		return nil, err
	}
	return m.localAddr(), nil
}

// CloseUnifiedUDP closes the shared QUIC mux (its listener + transport), then the
// master UDP socket + demux, if enabled.
func (f *ClientFactory) CloseUnifiedUDP() error {
	if m, ok := f.sharedQUIC.(*sharedQUICMux); ok && m != nil {
		_ = m.Close() //nolint:errcheck
	}
	if d, ok := f.udpDemux.(*udpDemux); ok && d != nil {
		return d.Close()
	}
	return nil
}

// sharedUDPConn returns the demux's virtual conn for proto when unified UDP is
// enabled, else nil (per-type binding).
func (f *ClientFactory) sharedUDPConn(proto udpProto) net.PacketConn {
	if d, ok := f.udpDemux.(*udpDemux); ok && d != nil {
		return d.Conn(proto)
	}
	return nil
}

// sharedUDPConnFor returns the shared conn for proto when its per-type port is 0, else nil,
// so one type can be pinned to its own port.
func (f *ClientFactory) sharedUDPConnFor(proto udpProto, perTypePort int) net.PacketConn {
	if perTypePort != 0 {
		return nil
	}
	return f.sharedUDPConn(proto)
}
