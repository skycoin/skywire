//go:build tinygo && 386 && !kcp_mmsg_off

package kcp

import "net"

// xlib-go's batch package calls socketcall through assembly on linux/386,
// which TinyGo cannot link. Use the generic read and write loops instead.
func newBatchConn(conn net.PacketConn) batchPacketConn {
	return nil
}
