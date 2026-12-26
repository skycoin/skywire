//go:build tinygo && !linux && !(js && wasm)

// Package network pkg/transport/network/webrtc_tinygo.go c2-net-transport
//
// WebRTC stub for TinyGo targets other than linux and browser, where pion does not compile.
// Dial and accept fail closed.
package network

import (
	"context"
	"errors"
	"io"
	"net"
)

var errWebRTCUnsupported = errors.New("webrtc: not supported on this TinyGo target")

func webrtcDial(_ context.Context, _ io.ReadWriteCloser, _ []string, _ func(string)) (net.Conn, error) {
	return nil, errWebRTCUnsupported
}

func webrtcAccept(_ context.Context, _ io.ReadWriteCloser, _ []string, _ func(string)) (net.Conn, error) {
	return nil, errWebRTCUnsupported
}

// WebRTCAvailable reports whether this runtime can construct a peer connection.
// These targets have neither pion nor RTCPeerConnection, so it never can.
func WebRTCAvailable() bool { return false }
