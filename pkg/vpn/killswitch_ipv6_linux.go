//go:build linux && !android

// Package vpn pkg/vpn/killswitch_ipv6_linux.go c3-app-vpn
package vpn

import (
	"fmt"

	"github.com/skycoin/skywire/pkg/vpn/netctl"
)

// The two halves of the IPv6 space, more specific than any default route.
const (
	ipv6FirstHalfAddr  = "::/1"
	ipv6SecondHalfAddr = "8000::/1"
)

// blockIPv6 routes all IPv6 into the TUN, where ipv6Refuser drops it. The routes go away
// with the TUN, also after a crash.
func (c *Client) blockIPv6(tunName string) error {
	if err := c.setSysPrivileges(); err != nil {
		return err
	}
	defer c.releaseSysPrivileges()
	for _, dst := range []string{ipv6FirstHalfAddr, ipv6SecondHalfAddr} {
		if err := netctl.RouteReplaceDev(dst, tunName); err != nil {
			if netctl.IPv6Routed() {
				return fmt.Errorf("error blocking IPv6 for the killswitch: %w", err)
			}
			c.logger().WithError(err).Info("IPv6 is not blocked, this host has no IPv6 route")
			return nil
		}
	}
	return nil
}

// allowIPv6 takes back what blockIPv6 did.
func (c *Client) allowIPv6(tunName string) {
	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges to allow IPv6")
		return
	}
	defer c.releaseSysPrivileges()
	for _, dst := range []string{ipv6FirstHalfAddr, ipv6SecondHalfAddr} {
		if err := netctl.RouteDelDev(dst, tunName); err != nil {
			c.logger().WithError(err).Debug("Error removing the IPv6 block, it goes away with the TUN")
		}
	}
}
