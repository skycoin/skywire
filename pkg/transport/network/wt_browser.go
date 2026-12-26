//go:build js && wasm

// Package network pkg/transport/network/wt_browser.go c2-net-transport
//
// Browser WT dial via dmsg.DialWebTransportJS, as webtransport-go needs UDP. Browsers cannot
// serve, so Start fails closed.
package network

import (
	"context"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

func wtDial(ctx context.Context, url string, certHashHex ...string) (net.Conn, error) {
	return dmsg.DialWebTransportJS(ctx, url, certHashHex...)
}

// Start implements Client: a browser tab cannot run the HTTP/3 WebTransport
// server a WT listener needs, so it fails closed (dial-only, like ws_browser).
func (c *wtClient) Start() error {
	return fmt.Errorf("wt: serving not supported in a browser (no HTTP/3 listener) — dial only: %w", ErrServeDialOnly)
}

// dialResolvedWT is in wt_browser_resolve.go (std-Go, via AR) or
// wt_browser_resolve_tinygo.go (table only).

// SetDmsgWTServer is a no-op in a browser, which serves no dmsg server.
func (f *ClientFactory) SetDmsgWTServer(any, func(net.Addr, [32]byte, [32]byte)) (bool, error) {
	return false, nil
}
