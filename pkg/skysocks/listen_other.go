//go:build !unix && !js

// Package skysocks pkg/skysocks/listen_other.go c4-app-proxy
package skysocks

import (
	"net"

	"github.com/0magnet/bottle/vnet"
)

// ReuseListen is a plain listen where the SO_REUSEADDR and SO_REUSEPORT options are not
// wired (windows, plan9), where the rebind race is rare.
func ReuseListen(addr string) (net.Listener, error) {
	// A host: or vnet: address is the OS loopback here. See bottle vnet.
	addr, _ = vnet.Split(addr)
	return net.Listen("tcp", addr)
}
