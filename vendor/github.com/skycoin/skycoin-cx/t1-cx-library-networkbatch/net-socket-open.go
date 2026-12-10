//go:build !js

package networkbatch

import (
	"net"
	"time"
)

// netTCPListenerOpen opens a TCP listener on address.
// VIOLATION STRHOT-360: B, net.Listen takes the address as a string, the view NetTCPListen passes.
func netTCPListenerOpen(address string) (net.Listener, error) {
	return net.Listen("tcp", address)
}

// netTCPStreamOpen connects to address over TCP.
// VIOLATION STRHOT-361: B, net.Dialer.Dial takes the address as a string, the view netTCPDialRun passes.
func netTCPStreamOpen(address string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: netDialTimeoutSeconds * time.Second}
	return dialer.Dial("tcp", address)
}
