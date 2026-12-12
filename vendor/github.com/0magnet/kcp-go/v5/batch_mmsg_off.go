//go:build kcp_mmsg_off

package kcp

import "net"

func newBatchConn(conn net.PacketConn) batchPacketConn {
	return nil
}
