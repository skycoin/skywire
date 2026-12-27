// Package appnet pkg/app/appnet/packet.go c2-vis-appsvc
//
// UDP-like datagrams over skywire with per-datagram AEAD (#2607). A Networker opts in
// by implementing PacketNetworker.

package appnet

import (
	"context"
	"errors"
	"net"
)

// ErrPacketNetworkerNotSupported is returned by DialPacket when the Networker for
// addr.Net does not implement PacketNetworker.
var ErrPacketNetworkerNotSupported = errors.New("appnet: networker does not support packet dialing")

// DatagramPacketConn is a net.PacketConn with MaxPayload (check it before WriteTo) and
// counters for full-queue drops and authentication failures.
type DatagramPacketConn interface {
	net.PacketConn

	// MaxPayload is the largest plaintext datagram WriteTo accepts.
	MaxPayload() int

	// InboundDropped is the count of inbound datagrams dropped
	// since conn construction due to a full receive queue.
	InboundDropped() uint64

	// AEADAuthFailures is the count of inbound datagrams dropped
	// since conn construction due to AEAD authentication failure.
	AEADAuthFailures() uint64
}

// PacketNetworker is the opt-in interface for datagram dialing, kept apart from
// Networker so implementations without datagrams stay valid.
type PacketNetworker interface {
	// DialPacketContext opens a datagram conn to addr, returning ctx.Err if canceled. The
	// conn is safe for concurrent use.
	DialPacketContext(ctx context.Context, addr Addr) (DatagramPacketConn, error)
}

// DialPacket opens a UDP-shaped conn to addr using a background
// context.
func DialPacket(addr Addr) (DatagramPacketConn, error) {
	return DialPacketContext(context.Background(), addr)
}

// DialPacketContext opens a lossy, unordered, encrypted datagram conn to addr. It needs
// a PacketNetworker, or returns ErrPacketNetworkerNotSupported.
func DialPacketContext(ctx context.Context, addr Addr) (DatagramPacketConn, error) {
	n, err := ResolveNetworker(addr.Net)
	if err != nil {
		return nil, err
	}
	pn, ok := n.(PacketNetworker)
	if !ok {
		return nil, ErrPacketNetworkerNotSupported
	}
	return pn.DialPacketContext(ctx, addr)
}
