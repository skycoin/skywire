//go:build linux && !android

package vpn

import (
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"

	"github.com/skycoin/skywire/pkg/vpn/netctl"
)

// TestKillswitchBlocksIPv6 needs its own network: go test -c, then unshare -rn.
func TestKillswitchBlocksIPv6(t *testing.T) {
	if err := netctl.LinkUp("lo"); err != nil {
		t.Skipf("not in a writable net namespace (run under `unshare -rn`): %v", err)
	}
	// The way out without a VPN: a dummy interface with a default route.
	require.NoError(t, netlink.LinkAdd(&netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "wan0"}}))
	require.NoError(t, netctl.LinkUp("wan0"))
	wan, err := netlink.LinkByName("wan0")
	require.NoError(t, err)
	addr, err := netlink.ParseAddr("2001:db8:1::2/64")
	require.NoError(t, err)
	addr.Flags = syscall.IFA_F_NODAD
	require.NoError(t, netlink.AddrAdd(wan, addr))
	_, all, err := net.ParseCIDR("::/0")
	require.NoError(t, err)
	require.NoError(t, netlink.RouteAdd(&netlink.Route{LinkIndex: wan.Attrs().Index, Dst: all, Gw: net.ParseIP("2001:db8:1::1")}))
	require.True(t, netctl.IPv6Routed())

	const outside = "2001:db8:2::1"
	device := func() string {
		routes, err := netlink.RouteGet(net.ParseIP(outside))
		require.NoError(t, err)
		link, err := netlink.LinkByIndex(routes[0].LinkIndex)
		require.NoError(t, err)
		return link.Attrs().Name
	}
	require.Equal(t, "wan0", device())

	tun, err := newTUNDevice()
	require.NoError(t, err)
	defer tun.Close() //nolint:errcheck
	require.NoError(t, netctl.LinkUp(tun.Name()))
	c := &Client{}
	require.NoError(t, c.blockIPv6(tun.Name()))
	require.NoError(t, c.blockIPv6(tun.Name()), "a reconnect sets the routes again")
	require.Equal(t, tun.Name(), device())

	forwarded := make(chan []byte, 16)
	go io.Copy(ipv6Refuser{tun: tun, next: writerFunc(func(p []byte) (int, error) { //nolint:errcheck
		forwarded <- append([]byte(nil), p...)
		return len(p), nil
	})}, tun)
	begun := time.Now()
	_, err = net.DialTimeout("tcp6", net.JoinHostPort(outside, "80"), 10*time.Second)
	require.True(t, errors.Is(err, syscall.EACCES), "got %v", err)
	require.Less(t, time.Since(begun), 2*time.Second)
	require.Empty(t, forwarded, "an IPv6 packet went on to the server")

	c.allowIPv6(tun.Name())
	require.Equal(t, "wan0", device())
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
