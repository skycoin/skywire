//go:build tinygo && js && wasm

// Package network pkg/transport/network/ws_browser.go c2-net-transport
//
// Browser WS dial via dmsg.DialWebSocketJS, as coder/websocket needs net/http, broken on
// TinyGo js. A tab cannot accept.
package network

import (
	"context"
	"net"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

func wsDial(ctx context.Context, url string) (net.Conn, error) {
	return dmsg.DialWebSocketJS(ctx, url)
}
