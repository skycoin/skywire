//go:build android

// Package vpn pkg/vpn/os_client_android.go c3-app-vpn
package vpn

import (
	"errors"
	"net/netip"

	"github.com/skycoin/skywire/pkg/skydns"
)

// Android half of os_client_linux.go. VpnService sets address, routes and DNS itself, so
// SetupTUN does it all and route calls are no-ops or drop the interface.

// DefaultNetworkGateway returns the unspecified address, since there is no readable
// routing table and route calls ignore the gateway.
func DefaultNetworkGateway() (netip.Addr, error) {
	return netip.IPv4Unspecified(), nil
}

// setupClientSysPrivileges is a no-op: an Android app is never privileged, and
// the operations that wanted CAP_NET_ADMIN are all gone from this build.
func setupClientSysPrivileges() (int, error) {
	return 0, nil
}

func releaseClientSysPrivileges(_ int) error {
	return nil
}

// SetupTUN establishes the interface with the server's parameters. ifcName is ignored, as
// the system names it.
func (c *Client) SetupTUN(_, ipCIDR, gateway string, mtu int) error {
	// tunMu is held here, so c.tun is stable. On Android it is always this type, and there is
	// no vpn-server since it could not route or NAT.
	tun, ok := c.tun.(*androidTUN)
	if !ok {
		return errors.New("SetupTUN: the TUN did not come from the Android VPN service")
	}

	dns := c.cfg.DNSAddr
	if c.mesh != nil {
		// SkyDNS answers inside the tunnel and asks c.cfg.DNSAddr for the rest.
		dns = skydns.ResolverAddr
	}

	return tun.establish(ipCIDR, gateway, mtu, dns)
}

// ChangeRoute is declared by VpnService.Builder at establish time.
func (c *Client) ChangeRoute(_, _ string) error { return nil }

// AddRoute is declared by VpnService.Builder at establish time.
func (c *Client) AddRoute(_, _ string) error { return nil }

// DeleteRoute drops the interface when the route being removed is the default
// one, which is the shared client routing traffic directly again.
func (c *Client) DeleteRoute(ip, _ string) error {
	if ip != ipv4FirstHalfAddr && ip != ipv4SecondHalfAddr {
		// A /32 direct route to a skywire service — never installed here.
		return nil
	}

	tun := c.androidTUN()
	if tun == nil {
		return nil
	}

	return tun.down()
}

// RevertDNS is a no-op: the resolver was the interface's, and it goes with it.
func (c *Client) RevertDNS() {}

// androidTUN returns the device under its lock, since DeleteRoute comes from
// routeTrafficDirectly, which does not hold tunMu.
func (c *Client) androidTUN() *androidTUN {
	c.tunMu.Lock()
	defer c.tunMu.Unlock()

	tun, _ := c.tun.(*androidTUN)

	return tun
}
