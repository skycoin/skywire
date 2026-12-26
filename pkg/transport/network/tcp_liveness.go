// Package network pkg/transport/network/tcp_liveness.go c2-net-transport
package network

import (
	"net"
	"time"
)

// Kernel TCP liveness detects silently dead peers faster than transport pings.
// TCP_USER_TIMEOUT is linux/android only (tcp_usertimeout_*.go).
const (
	tcpKeepAliveIdle     = 15 * time.Second
	tcpKeepAliveInterval = 5 * time.Second
	tcpKeepAliveCount    = 4
	tcpUserTimeout       = 30 * time.Second
)

// configureTCPLiveness enables fast silent-death detection on a TCP transport.
func configureTCPLiveness(c *net.TCPConn) {
	_ = c.SetKeepAliveConfig(net.KeepAliveConfig{ //nolint:errcheck
		Enable:   true,
		Idle:     tcpKeepAliveIdle,
		Interval: tcpKeepAliveInterval,
		Count:    tcpKeepAliveCount,
	})
	_ = setTCPUserTimeout(c, tcpUserTimeout) //nolint:errcheck
}
