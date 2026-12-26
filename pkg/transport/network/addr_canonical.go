// Package network pkg/transport/network/addr_canonical.go c2-net-transport
package network

import "net"

// canonicalAddr returns "" for an empty raw, which callers read as no v6, and appends port to
// a bare host.
func canonicalAddr(raw, port string) string {
	if raw == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(raw); err != nil {
		return net.JoinHostPort(raw, port)
	}
	return raw
}
