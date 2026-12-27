// Package meshgw pkg/vpnrouter/meshgw/origdst_other.go c3-app-vpn
//go:build !linux

package meshgw

import (
	"errors"
	"net"
)

// originalDst needs Linux's SO_ORIGINAL_DST. This stub keeps the package building
// elsewhere.
func originalDst(_ *net.TCPConn) (net.IP, uint16, error) {
	return nil, 0, errors.New("meshgw: transparent proxy is only supported on Linux")
}
