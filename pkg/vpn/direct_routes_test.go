package vpn

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
)

// routeRecorder stands in for the OS routing table.
type routeRecorder struct{ installed map[string]bool }

func testClient(t *testing.T, pinned ...string) (*Client, *routeRecorder) {
	t.Helper()
	rr := &routeRecorder{installed: map[string]bool{}}
	c := &Client{closeC: make(chan struct{})}
	for _, p := range pinned {
		c.directIPs = append(c.directIPs, netip.MustParseAddr(p))
		rr.installed[p] = true
	}
	c.addDirect = func(ip netip.Addr) error { rr.installed[ip.String()] = true; return nil }
	c.delDirect = func(ip netip.Addr) error { delete(rr.installed, ip.String()); return nil }
	c.initDirectRoutes()
	return c, rr
}

// TestSharedIPKeepsItsRouteUntilTheLastUserCloses: two transports to one
// IP; the first to close must not pull the route from under the second.
func TestSharedIPKeepsItsRouteUntilTheLastUserCloses(t *testing.T) {
	c, rr := testClient(t)
	ip := netip.MustParseAddr("203.0.113.7")
	require.NoError(t, c.AddDirectRoute(ip))
	require.NoError(t, c.AddDirectRoute(ip))
	require.True(t, rr.installed["203.0.113.7"])

	require.NoError(t, c.RemoveDirectRoute(ip))
	require.True(t, rr.installed["203.0.113.7"], "one user left")
	require.NoError(t, c.RemoveDirectRoute(ip))
	require.False(t, rr.installed["203.0.113.7"], "last user gone")

	require.NoError(t, c.RemoveDirectRoute(ip), "an extra close is harmless")
	require.NoError(t, c.AddDirectRoute(ip))
	require.True(t, rr.installed["203.0.113.7"], "and a new dial installs it again")
}

// TestPinnedRoutesSurviveCloses: the IPs named at start (discovery,
// the sessions up then) keep their routes whatever closes later.
func TestPinnedRoutesSurviveCloses(t *testing.T) {
	c, rr := testClient(t, "198.51.100.1")
	ip := netip.MustParseAddr("198.51.100.1")
	require.NoError(t, c.AddDirectRoute(ip))
	require.NoError(t, c.RemoveDirectRoute(ip))
	require.NoError(t, c.RemoveDirectRoute(ip))
	require.True(t, rr.installed["198.51.100.1"])
}

// gwTable is a route table that remembers the gateway of each route.
type gwTable struct {
	c      *Client
	routes map[string]string // ip -> gateway
	failOn string            // an add to this ip fails
	gone   bool              // the old routes vanished with their interface
}

func repinClient(t *testing.T, ips ...string) (*Client, *gwTable) {
	t.Helper()
	const gw = "192.168.1.1"
	c := &Client{closeC: make(chan struct{}), defaultGateway: netip.MustParseAddr(gw)}
	tb := &gwTable{c: c, routes: map[string]string{}}
	for _, ip := range ips {
		c.directIPs = append(c.directIPs, netip.MustParseAddr(ip))
		tb.routes[ip] = gw
	}
	c.addDirect = func(ip netip.Addr) error {
		if ip.String() == tb.failOn {
			return errors.New("add failed")
		}
		tb.routes[ip.String()] = c.defaultGateway.String()
		return nil
	}
	c.delDirect = func(ip netip.Addr) error {
		if tb.gone {
			return errors.New("no such route")
		}
		if tb.routes[ip.String()] != c.defaultGateway.String() {
			t.Errorf("delete of %s must name the gateway it was added with", ip)
		}
		delete(tb.routes, ip.String())
		return nil
	}
	c.initDirectRoutes()
	return c, tb
}

func TestRepinMovesEveryRouteToTheNewGateway(t *testing.T) {
	c, tb := repinClient(t, "203.0.113.10", "198.51.100.20")
	c.gatewayFn = func() (netip.Addr, error) { return netip.MustParseAddr("10.64.0.1"), nil }

	gw, changed, err := c.RepinDirectRoutes()
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "10.64.0.1", gw.String())
	require.Equal(t, map[string]string{"203.0.113.10": "10.64.0.1", "198.51.100.20": "10.64.0.1"}, tb.routes)
	require.Equal(t, "10.64.0.1", c.gateway().String(), "the handshake reserves the new gateway")

	// A route added after the move goes through the new gateway too.
	require.NoError(t, c.AddDirectRoute(netip.MustParseAddr("192.0.2.30")))
	require.Equal(t, "10.64.0.1", tb.routes["192.0.2.30"])

	// The same gateway again is a no-op.
	_, changed, err = c.RepinDirectRoutes()
	require.NoError(t, err)
	require.False(t, changed)
}

// The old interface took its routes with it: the deletes fail, the adds
// still happen, and one failed add is reported without stopping the rest.
func TestRepinSurvivesVanishedRoutesAndReportsFailures(t *testing.T) {
	c, tb := repinClient(t, "203.0.113.10", "198.51.100.20")
	tb.gone = true
	tb.failOn = "203.0.113.10"
	c.gatewayFn = func() (netip.Addr, error) { return netip.MustParseAddr("172.20.10.1"), nil }

	_, changed, err := c.RepinDirectRoutes()
	require.True(t, changed)
	require.Error(t, err)
	require.Equal(t, "172.20.10.1", tb.routes["198.51.100.20"])
}

func TestRepinNeedsAGateway(t *testing.T) {
	c, tb := repinClient(t, "203.0.113.10")
	c.gatewayFn = func() (netip.Addr, error) { return netip.Addr{}, errors.New("no route") }
	_, _, err := c.RepinDirectRoutes()
	require.Error(t, err)
	c.gatewayFn = func() (netip.Addr, error) { return netip.IPv4Unspecified(), nil }
	_, _, err = c.RepinDirectRoutes()
	require.Error(t, err)
	require.Equal(t, "192.168.1.1", tb.routes["203.0.113.10"], "routes stay when there is nothing to move to")
}

// TestDirectRouteSkipsIPv6: a tester's Pi failed to start the vpn client
// because a transport peer had an IPv6 address and "route add <ipv6>/32 via
// <ipv4 gateway>" is refused. The tunnel takes only IPv4, so IPv6 needs no
// direct route.
func TestDirectRouteSkipsIPv6(t *testing.T) {
	for addr, want := range map[string]bool{
		"203.0.113.7":        true,
		"::ffff:203.0.113.7": true,
		"127.0.0.1":          false,
		"2001:db8::1":        false,
		"::1":                false,
	} {
		require.Equal(t, want, directRouteNeeded(netip.MustParseAddr(addr)), addr)
	}
	c := &Client{closeC: make(chan struct{})}
	require.NoError(t, c.setupDirectRoute(netip.MustParseAddr("2001:db8::1")))
	require.NoError(t, c.removeDirectRoute(netip.MustParseAddr("2001:db8::1")))
}

// TestDirectRoutesUndoneOnFailure: when one direct route fails, Serve
// returns before it defers the cleanup, so the routes added before the
// failure must be removed by setupDirectRoutes itself.
func TestDirectRoutesUndoneOnFailure(t *testing.T) {
	c, rr := testClient(t)
	c.directIPs = []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3")}
	failing := errors.New("route refused")
	c.addDirect = func(ip netip.Addr) error {
		if ip.String() == "192.0.2.3" {
			return failing
		}
		rr.installed[ip.String()] = true
		return nil
	}
	require.ErrorIs(t, c.setupDirectRoutes(), failing)
	require.Empty(t, rr.installed)
}

// After a reconnect to the same network the gateway is the same but the kernel
// dropped the routes with the link.
func TestRepinPutsRoutesBackOnTheSameGateway(t *testing.T) {
	c, tb := repinClient(t, "203.0.113.10")
	c.gatewayFn = func() (netip.Addr, error) { return netip.MustParseAddr("192.168.1.1"), nil }
	clear(tb.routes)
	_, changed, err := c.RepinDirectRoutes()
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, map[string]string{"203.0.113.10": "192.168.1.1"}, tb.routes)
}
