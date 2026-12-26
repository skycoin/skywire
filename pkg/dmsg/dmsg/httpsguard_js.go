//go:build js && wasm

// Package dmsg pkg/dmsg/dmsg/httpsguard_js.go c1-net-dmsg
package dmsg

import (
	"strings"
	"syscall/js"
)

// pageHTTPS reports whether the wasm page is HTTPS, where the browser forbids ws://.
func pageHTTPS() bool {
	loc := js.Global().Get("location")
	if !loc.Truthy() {
		return false
	}
	return loc.Get("protocol").String() == "https:"
}

// insecureWSBlocked reports whether url is ws:// on an HTTPS page. Check before constructing
// the WebSocket, to get a Go error, not a browser throw.
func insecureWSBlocked(url string) bool {
	return pageHTTPS() && strings.HasPrefix(strings.ToLower(strings.TrimSpace(url)), "ws://")
}
