//go:build js && wasm

// Package network pkg/transport/network/webrtc_capability_browser.go c2-net-transport
//
// Runtime probe for browser WebRTC, as one wasm binary runs with or without it depending on
// the realm, such as a plain Web Worker.
package network

import "syscall/js"

// WebRTCAvailable reports whether this realm can make a peer connection, using the same
// lookup order as newPeerConnection.
func WebRTCAvailable() bool {
	return js.Global().Get("__skywireRTC").Truthy() || js.Global().Get("RTCPeerConnection").Truthy()
}
