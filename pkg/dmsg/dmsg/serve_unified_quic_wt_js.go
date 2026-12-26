//go:build js && wasm

// Package dmsg pkg/dmsg/dmsg/serve_unified_quic_wt_js.go c1-net-dmsg
//
// On js/wasm WebTransport server code does not build, so this degrades to plain QUIC and only
// lets callers compile.
package dmsg

import (
	"net"

	"github.com/skycoin/skywire/pkg/skyquic"
)

// ServeUnifiedQUIC on js/wasm serves QUIC only; advertisedWTURL is ignored.
func (s *Server) ServeUnifiedQUIC(udpConn net.PacketConn, advertisedUDPAddr, advertisedWTURL string) error {
	if advertisedWTURL != "" {
		s.log.Warn("dmsg-wt: WebTransport serving is unavailable on js/wasm; serving QUIC only")
	}
	return s.ServeQUIC(udpConn, advertisedUDPAddr)
}

// ServeWebTransport is unavailable on js/wasm. It lets callers compile and blocks until the
// server closes.
func (s *Server) ServeWebTransport(_ net.PacketConn, _ string, _ *skyquic.RotatingWebTransportCert) error {
	s.log.Warn("dmsg-wt: WebTransport serving is unavailable on js/wasm")
	<-s.done
	return nil
}
