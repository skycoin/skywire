//go:build tinygo && js

// Package network pkg/transport/network/ws_tinygo.go c2-net-transport
//
// TinyGo WS serve side, where Start fails closed. Dialing is in ws_browser.go.
package network

import (
	"errors"
)

// errWSServe is returned by Start on TinyGo (no listening socket).
var errWSServe = errors.New("ws: serving not supported on this build (TinyGo) — a browser/embedded target has no listening socket")

// errWSDial is returned by the WS dial stub on non-browser TinyGo targets.
var errWSDial = errors.New("ws: WebSocket dial not supported on this TinyGo target")

// Start implements Client: a browser/embedded TinyGo target cannot accept WS.
func (c *wsClient) Start() error {
	return errWSServe
}
