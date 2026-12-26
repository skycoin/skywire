//go:build !(tinygo && js)

// Package network pkg/transport/network/tcp_tune_native.go c2-net-transport
package network

import (
	"net"

	"github.com/soheilhy/cmux"
)

// tuneTCPConn sets TCP_NODELAY, keepalive and TCP_NOTSENT_LOWAT, a no-op for non-TCP. TinyGo
// lacks these, so tcp_tune_tinygo.go stubs it.
func tuneTCPConn(conn net.Conn) {
	if tcpConn, ok := unwrapTCPConn(conn); ok {
		_ = tcpConn.SetNoDelay(true) //nolint:errcheck
		configureTCPLiveness(tcpConn)
		configureTCPQueue(tcpConn)
	}
}

// unwrapTCPConn finds the TCP conn under conn, since cmux wraps those on the shared port and
// they would miss tuning.
func unwrapTCPConn(conn net.Conn) (*net.TCPConn, bool) {
	if mc, ok := conn.(*cmux.MuxConn); ok {
		conn = mc.Conn
	}
	tc, ok := conn.(*net.TCPConn)
	return tc, ok
}

func tcpConnLinkStats(conn net.Conn) *LinkStats {
	if tc, ok := unwrapTCPConn(conn); ok {
		return tcpLinkStats(tc)
	}
	return nil
}
