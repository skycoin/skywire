// Package dmsg pkg/dmsg/dmsg/serve_unified.go c1-net-dmsg
// WebSocket on ONE listener / advertised ip:port.
package dmsg

import (
	"net"

	"github.com/soheilhy/cmux"
)

// ServeWithWS serves raw dmsg and WebSocket on one listener, telling them apart by first
// bytes, and advertises both. It blocks until a sub-server returns.
func (s *Server) ServeWithWS(lis net.Listener, advertisedAddr, advertisedWSURL string) error {
	// Set the WS address before Serve registers, so the first entry carries it.
	s.setAdvertisedWSAddr(advertisedWSURL)

	m := cmux.New(lis)
	m.SetReadTimeout(2 * HandshakeTimeout) // a peer that sends nothing must not stay
	httpL := m.Match(cmux.HTTP1Fast())     // the WS upgrade is an HTTP/1 request
	rawL := m.Match(cmux.Any())            // everything else is raw dmsg (Noise)

	errCh := make(chan error, 3)
	go func() { errCh <- s.Serve(rawL, advertisedAddr) }()
	go func() { errCh <- s.ServeWS(httpL, advertisedWSURL) }()
	go func() { errCh <- m.Serve() }()
	return <-errCh
}
