//go:build linux && !android

// Package vpn pkg/vpn/os_client_linux.go c3-app-vpn
package vpn

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/syndtr/gocapability/capability"
	"golang.org/x/sys/unix"

	"github.com/skycoin/skywire/pkg/util/osutil"
	"github.com/skycoin/skywire/pkg/vpn/netctl"
)

// DefaultNetworkGateway fetches system's default network gateway: that of the
// IPv4 default route with the lowest metric. It reads the kernel's routing
// table, so it works where starting a shell does not.
func DefaultNetworkGateway() (netip.Addr, error) {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return netip.Addr{}, err
	}
	defer f.Close() //nolint:errcheck // read-only
	return defaultRouteGateway(f)
}

// defaultRouteGateway reads a /proc/net/route table. Its addresses are hex in
// host byte order (proc(5), /proc/net/route).
func defaultRouteGateway(r io.Reader) (netip.Addr, error) {
	const rtfUp, rtfGateway = 0x1, 0x2
	var gw netip.Addr
	best := -1
	s := bufio.NewScanner(r)
	s.Scan() // the header
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 32)
		if err != nil || flags&(rtfUp|rtfGateway) != rtfUp|rtfGateway {
			continue
		}
		hex, err := strconv.ParseUint(f[2], 16, 32)
		if err != nil {
			continue
		}
		metric, _ := strconv.Atoi(f[6]) //nolint:errcheck // 0 sorts first, as it would
		if best >= 0 && metric >= best {
			continue
		}
		var a [4]byte
		binary.NativeEndian.PutUint32(a[:], uint32(hex))
		gw, best = netip.AddrFrom4(a), metric
	}
	if !gw.IsValid() {
		return netip.Addr{}, errCouldFindDefaultNetworkGateway
	}
	return gw, nil
}

func setupClientSysPrivileges() (int, error) {
	var err error

	var caps capability.Capabilities

	caps, err = capability.NewPid2(0)
	if err != nil {
		err = fmt.Errorf("failed to init capabilities: %w", err)
		return 0, err
	}

	err = caps.Load()
	if err != nil {
		err = fmt.Errorf("failed to load capabilities: %w", err)
		return 0, err
	}

	// set `CAP_NET_ADMIN` capability to needed caps sets.
	caps.Set(capability.CAPS|capability.BOUNDS|capability.AMBIENT, capability.CAP_NET_ADMIN)
	err = caps.Apply(capability.CAPS | capability.BOUNDS | capability.AMBIENT)
	if err != nil {
		err = fmt.Errorf("failed to apply capabilties: %w", err)
		return 0, err
	}

	// let child process keep caps sets from the parent, so we may do calls to
	// system utilities with these caps.
	err = unix.Prctl(unix.PR_SET_KEEPCAPS, 1, 0, 0, 0)
	if err != nil {
		err = fmt.Errorf("failed to set PR_SET_KEEPCAPS: %w", err)
		return 0, err
	}

	return 0, nil
}

func releaseClientSysPrivileges(_ int) error {
	return nil
}

// SetupTUN sets the allocated TUN interface up, setting its IP, gateway, netmask and MTU.
func (c *Client) SetupTUN(ifcName, ipCIDR, gateway string, mtu int) error {
	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for SetupTUN")
		return err
	}
	// Replace, not add: the TUN is kept over a reconnect and may have the address.
	if err := netctl.AddrReplace(ifcName, ipCIDR); err != nil {
		c.releaseSysPrivileges()
		return fmt.Errorf("error assigning IP: %w", err)
	}
	c.releaseSysPrivileges()

	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for SetupTUN")
		return err
	}
	if err := netctl.SetMTU(ifcName, mtu); err != nil {
		c.releaseSysPrivileges()
		return fmt.Errorf("error setting MTU: %w", err)
	}
	c.releaseSysPrivileges()

	ip, _, err := parseCIDR(ipCIDR)
	if err != nil {
		return fmt.Errorf("error parsing IP CIDR: %w", err)
	}

	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for SetupTUN")
		return err
	}
	if err := netctl.LinkUp(ifcName); err != nil {
		c.releaseSysPrivileges()
		return fmt.Errorf("error setting interface up: %w", err)
	}
	c.releaseSysPrivileges()
	if c.cfg.DNSAddr != "" {
		if err := c.SetupDNS(); err != nil {
			c.logger().WithError(err).Warn("Error setting DNS for interface")
		}
	}

	// TODO (mrpalide): due to nmcli functionality, we should wait for reload network manager after use it for set DNS, then add routes
	// if we skip this stop here for a little (5) seconds, we lost all routes that will add by ip command
	// also we should fix it later, when nmcli guys add --preserved-external-ip flag due to this command:
	// https://gitlab.freedesktop.org/NetworkManager/NetworkManager/-/issues/1167#note_1690288
	time.Sleep(5 * time.Second)

	// NetworkManager can take the address off the TUN or set it down while it
	// reloads, and the route below then fails with "network is unreachable".
	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for SetupTUN")
		return err
	}
	if err := netctl.AddrReplace(ifcName, ipCIDR); err != nil {
		c.releaseSysPrivileges()
		return fmt.Errorf("error assigning IP: %w", err)
	}
	if err := netctl.LinkUp(ifcName); err != nil {
		c.releaseSysPrivileges()
		return fmt.Errorf("error setting interface up: %w", err)
	}
	c.releaseSysPrivileges()

	if err := c.AddRoute(ip, gateway); err != nil {
		return fmt.Errorf("error setting gateway for interface: %w", err)
	}

	return nil
}

// ChangeRoute changes current route to `ip` to go through the `gateway`
// in the OS routing table.
func (c *Client) ChangeRoute(ip, gateway string) error {
	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for ChangeRoute")
		return err
	}
	defer c.releaseSysPrivileges()
	return netctl.RouteReplaceViaGateway(ip, gateway)
}

// AddRoute routes `ip` through the `gateway`, also when a run that crashed on
// another network left a route to it.
func (c *Client) AddRoute(ip, gateway string) error {
	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for AddRoute")
		return err
	}
	defer c.releaseSysPrivileges()
	return mapRouteAddErr(netctl.RouteReplaceViaGateway(ip, gateway))
}

// DeleteRoute removes route to `ip` with `netmask` through the `gateway` from the OS routing table.
func (c *Client) DeleteRoute(ip, gateway string) error {
	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for DeleteRoute")
		return err
	}
	defer c.releaseSysPrivileges()
	return netctl.RouteDelViaGateway(ip, gateway)
}

// SetupDNS set dns address for TUN device on tun0
func (c *Client) SetupDNS() error {
	c.logger().Infof("Set DNS on TUN %s", c.tun.Name())
	if err := c.setSysPrivileges(); err != nil {
		c.logger().WithError(err).Error("Failed to setup system privileges for AddDNS")
		return err
	}
	err := osutil.Run("nmcli", "dev", "mod", c.tun.Name(), "+ipv4.dns", c.cfg.DNSAddr)
	c.releaseSysPrivileges()

	return err
}

// RevertDNS trying to revert DNS values same as before starting vpn-client if it changed
func (c *Client) RevertDNS() {
	if c.cfg.DNSAddr != "" {
		if err := c.setSysPrivileges(); err != nil {
			c.logger().WithError(err).Error("Failed to setup system privileges for RevertDNS")
			return
		}
		err := osutil.Run("nmcli", "dev", "mod", c.tun.Name(), "-ipv4.dns", "0")
		if err != nil {
			c.logger().WithError(err).Warn("Failed to revert DNS")
		}
		c.releaseSysPrivileges()
	}
}
