//go:build !js

package network

import (
	"context"
	"net"
	"testing"
	"time"

	kcp "github.com/0magnet/kcp-go/v5"
	"github.com/AudriusButkevicius/pfilter"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/transport/network/handshake"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

func setIPv6Routed(t *testing.T, routed bool) {
	t.Helper()
	prev := ipv6Routed
	ipv6Routed = func() bool { return routed }
	t.Cleanup(func() { ipv6Routed = prev })
}

func listenLoopback6(t *testing.T) net.PacketConn {
	t.Helper()
	pc, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() }) //nolint:errcheck
	return pc
}

// The peer declares a bare IPv6 address next to an IPv4 one that never answers.
func TestSudphDialsOverIPv6(t *testing.T) {
	setIPv6Routed(t, true)
	srv := listenLoopback6(t)
	srvFilter := pfilter.NewPacketFilter(srv)
	l, err := kcp.ServeConn(nil, 0, 0, pushPacketConn(srvFilter.NewConn(20, nil)))
	require.NoError(t, err)
	srvFilter.Start()
	defer l.Close() //nolint:errcheck
	_, port, err := net.SplitHostPort(srv.LocalAddr().String())
	require.NoError(t, err)

	server := newTestSudph(t, &addrresolver.MockAPIClient{})
	go func() {
		conn, err := l.AcceptKCP()
		if err != nil {
			return
		}
		hs := handshake.ResponderHandshake(func(handshake.Frame2) error { return nil })
		_, _ = server.wrapTransport(conn, hs, false, func() {}) //nolint:errcheck
	}()

	ar := &addrresolver.MockAPIClient{}
	ar.On("LocalPublicIP").Return("")
	ar.On("Resolve", mock.Anything, mock.Anything, mock.Anything).Return(addrresolver.VisorData{
		RemoteAddr:     "127.0.0.1:9",
		RemoteAddrV6:   "::1",
		LocalAddresses: addrresolver.LocalAddresses{Port: port},
	}, nil)
	c := newTestSudph(t, ar)
	c.packetListener, err = net.ListenPacket("udp", ":0")
	require.NoError(t, err)
	defer c.packetListener.Close() //nolint:errcheck
	c.filter = pfilter.NewPacketFilter(c.packetListener)
	c.filter.Start()

	start := time.Now()
	tp, err := c.Dial(context.Background(), server.PK(), 1)
	require.NoError(t, err)
	require.Less(t, time.Since(start), v6HeadStartSettled)
	require.Equal(t, server.PK(), tp.RemotePK())
	require.NoError(t, tp.Close())
}

func TestSudphPunchesIPv6(t *testing.T) {
	setIPv6Routed(t, true)
	peer := listenLoopback6(t)
	conn, err := net.ListenPacket("udp", ":0")
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck
	ar := &addrresolver.MockAPIClient{}
	ar.On("LocalPublicIP").Return("")
	addrs := make(chan addrresolver.RemoteVisor, 1)
	addrs <- addrresolver.RemoteVisor{Addr: "127.0.0.1:9", AddrV6: peer.LocalAddr().String()}
	close(addrs)
	newTestSudph(t, ar).acceptAddresses(conn, addrs)

	require.NoError(t, peer.SetReadDeadline(time.Now().Add(3*time.Second)))
	buf := make([]byte, 64)
	n, _, err := peer.ReadFrom(buf)
	require.NoError(t, err)
	require.Equal(t, holePunchMessage, string(buf[:n]))
}

func TestDialVisorSkipsIPv6WithoutARoute(t *testing.T) {
	setIPv6Routed(t, false)
	lPK, _ := keyPair(t)
	remote, _ := keyPair(t)
	ar := &addrresolver.MockAPIClient{}
	ar.On("LocalPublicIP").Return("")
	ar.On("Resolve", mock.Anything, mock.Anything, remote).Return(addrresolver.VisorData{
		RemoteAddr:     "1.2.3.4",
		RemoteAddrV6:   "2600::1",
		LocalAddresses: addrresolver.LocalAddresses{Port: "5"},
	}, nil)
	var dialed []string
	_, err := newTestResolvedClient(types.STCPR, lPK, ar).dialVisor(context.Background(), remote, recordDial(&dialed, nil))
	require.NoError(t, err)
	require.Equal(t, []string{"1.2.3.4:5"}, dialed)
}

// The QUIC dial binds this wildcard address, which has to carry IPv6 as well.
func TestQUICDialSocketCarriesIPv6(t *testing.T) {
	peer := listenLoopback6(t)
	conn, err := OSSockets{}.ListenPacket("udp", "0.0.0.0:0")
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck
	_, err = conn.WriteTo([]byte("x"), peer.LocalAddr())
	require.NoError(t, err)
}
