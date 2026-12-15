//go:build !linux || android

// Package netutil pkg/netutil/interfaces.go c0-com-util
package netutil

import (
	"net"

	"github.com/wlynxg/anet"
)

// Interfaces lists the network interfaces. anet works around Android
// denying the netlink dump net.Interfaces uses, and is net elsewhere.
func Interfaces() ([]net.Interface, error) {
	return anet.Interfaces()
}

// InterfaceAddrs lists the addresses of one interface.
func InterfaceAddrs(ifi *net.Interface) ([]net.Addr, error) {
	return anet.InterfaceAddrsByInterface(ifi)
}
