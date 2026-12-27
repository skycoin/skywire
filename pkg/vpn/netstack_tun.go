// Package vpn pkg/vpn/netstack_tun.go c3-app-vpn
//
// A gVisor netstack behind the TUNDevice interface, the TUN on js/wasm. NetstackDial opens
// connections inside it, which the serve loop carries to the server, without root.
package vpn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

const netstackNICID = 1

// netstackTUN adapts a gVisor channel endpoint to TUNDevice, one IP packet per Read and
// Write. Close unblocks Read with io.EOF.
type netstackTUN struct {
	stack *stack.Stack
	ep    *channel.Endpoint

	ctx    context.Context
	cancel context.CancelFunc

	closeOnce sync.Once
	closed    chan struct{}
}

// newNetstackTUN constructs the stack and its NIC. The device carries no
// address until configure (SetupTUN) assigns the server-allocated tunnel IP.
func newNetstackTUN() (*netstackTUN, error) {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
	})
	ep := channel.New(512, TUNMTU, "")
	if err := s.CreateNIC(netstackNICID, ep); err != nil {
		s.Destroy()
		return nil, fmt.Errorf("netstack: CreateNIC: %s", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &netstackTUN{
		stack:  s,
		ep:     ep,
		ctx:    ctx,
		cancel: cancel,
		closed: make(chan struct{}),
	}, nil
}

// configure assigns the tunnel address and default route. The js SetupTUN calls it once
// the handshake has allocated an IP.
func (t *netstackTUN) configure(ipCIDR string) error {
	pfx, err := netip.ParsePrefix(ipCIDR)
	if err != nil {
		return fmt.Errorf("netstack: parse tunnel address %q: %w", ipCIDR, err)
	}
	a := pfx.Addr().As4()
	protoAddr := tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: netip.PrefixFrom(netip.AddrFrom4(a), pfx.Bits()),
	}
	if err := t.stack.AddProtocolAddress(netstackNICID, protoAddr, stack.AddressProperties{}); err != nil {
		return fmt.Errorf("netstack: AddProtocolAddress: %s", err)
	}
	t.stack.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: netstackNICID},
	})
	return nil
}

// Read blocks for one outbound IP packet, the one-packet-per-read contract io.Copy
// relies on.
func (t *netstackTUN) Read(p []byte) (int, error) {
	pkt := t.ep.ReadContext(t.ctx)
	if pkt == nil {
		return 0, io.EOF
	}
	v := pkt.ToView()
	n, err := v.Read(p)
	pkt.DecRef()
	if err != nil && err != io.EOF {
		return 0, err
	}
	if v.Size() > 0 {
		return n, fmt.Errorf("netstack: packet of %d bytes truncated by %d-byte read buffer", n+v.Size(), len(p))
	}
	return n, nil
}

// Write injects one inbound IP packet (a frame the vpn-server sent us).
func (t *netstackTUN) Write(p []byte) (int, error) {
	select {
	case <-t.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithData(append([]byte(nil), p...)),
	})
	t.ep.InjectInbound(header.IPv4ProtocolNumber, pkt)
	pkt.DecRef()
	return len(p), nil
}

func (t *netstackTUN) Close() error {
	t.closeOnce.Do(func() {
		close(t.closed)
		t.cancel()
		t.stack.Destroy()
	})
	return nil
}

// Name mirrors a platform interface name; purely informational here.
func (t *netstackTUN) Name() string { return "netstack0" }

// errNoNetstack is returned by the dial helpers before the tunnel is up.
var errNoNetstack = errors.New("vpn: netstack tunnel is not up")

// NetstackDial dials tcp or udp through the tunnel. host must be an IPv4 literal, so the
// caller resolves names.
func (c *Client) NetstackDial(ctx context.Context, network, address string) (net.Conn, error) {
	c.tunMu.Lock()
	t, ok := c.tun.(*netstackTUN)
	created := c.tunCreated
	c.tunMu.Unlock()
	if !ok || !created {
		return nil, errNoNetstack
	}
	return t.dial(ctx, network, address)
}

// dial opens a connection inside the stack (see NetstackDial).
func (t *netstackTUN) dial(ctx context.Context, network, address string) (net.Conn, error) {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, fmt.Errorf("vpn: NetstackDial wants ip:port, got %q: %w", address, err)
	}
	if !ap.Addr().Is4() {
		return nil, fmt.Errorf("vpn: NetstackDial is IPv4-only, got %q", address)
	}
	full := tcpip.FullAddress{
		NIC:  netstackNICID,
		Addr: netip.AddrFrom4(ap.Addr().As4()),
		Port: ap.Port(),
	}
	switch network {
	case "tcp", "tcp4":
		return gonet.DialContextTCP(ctx, t.stack, full, ipv4.ProtocolNumber)
	case "udp", "udp4":
		return gonet.DialUDP(t.stack, nil, &full, ipv4.ProtocolNumber)
	default:
		return nil, fmt.Errorf("vpn: NetstackDial does not support network %q", network)
	}
}
