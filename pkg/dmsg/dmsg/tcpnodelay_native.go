// Package dmsg pkg/dmsg/dmsg/tcpnodelay_native.go c1-net-dmsg
package dmsg

import (
	"net"
)

// setTCPNoDelay disables Nagle, which delays dmsg's many small writes. TinyGo lacks
// SetNoDelay, so it is a no-op there.
func setTCPNoDelay(c *net.TCPConn) { _ = c.SetNoDelay(true) } //nolint:errcheck
