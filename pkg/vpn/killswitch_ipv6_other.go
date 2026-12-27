//go:build !linux || android

// Package vpn pkg/vpn/killswitch_ipv6_other.go c3-app-vpn
package vpn

import "runtime"

// blockIPv6 does nothing here. Android blocks IPv6 itself for a VPN without IPv6
// (VpnService.Builder.allowFamily), and in a browser the TUN is the tab's own.
func (c *Client) blockIPv6(_ string) error {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		c.logger().Warnf("The killswitch blocks only IPv4 on %s, IPv6 goes around the VPN", runtime.GOOS)
	}
	return nil
}

func (c *Client) allowIPv6(_ string) {}
