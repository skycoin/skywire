// Package vpn pkg/vpn/router.go c3-app-vpn
package vpn

import (
	"fmt"
	"net"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skynetca"
	"github.com/skycoin/skywire/pkg/vpnrouter/meshgw"
)

// A Router makes a visor a VPN gateway, serving LAN or WiFi clients (DHCP and DNS) and
// NATing them into the tunnel that vpn-client owns. Enable both apps.

// RouterConfig is the platform-neutral configuration for a VPN router.
type RouterConfig struct {
	// LANInterface is the downstream interface, a wired NIC (eth1) or an AP-capable wireless
	// one (wlan0).
	LANInterface string

	// TUNInterface is the VPN tunnel to masquerade into, owned by vpn-client. Empty means the
	// first tun* interface.
	TUNInterface string

	// Gateway is the router's own address on the downstream subnet (the default
	// gateway handed to clients), e.g. 192.168.42.1.
	Gateway net.IP

	// Subnet is the downstream network in CIDR form, e.g. 192.168.42.0/24.
	Subnet *net.IPNet

	// DHCPStart and DHCPEnd bound the DHCP address pool. Both must lie inside
	// Subnet. Zero values default to .10 … .254 of the subnet.
	DHCPStart net.IP
	DHCPEnd   net.IP

	// DNS is the resolver advertised to clients over DHCP (e.g. 1.1.1.1). Zero
	// value defaults to the Gateway (dnsmasq then resolves for clients).
	DNS net.IP

	// LeaseTime is the DHCP lease duration in dnsmasq form (e.g. "12h"). Empty
	// defaults to "12h".
	LeaseTime string

	// WiFi, when non-nil, additionally runs hostapd to create a WiFi AP on
	// LANInterface. Nil = ethernet-out (no AP).
	WiFi *WiFiConfig

	// MeshDial, when non-nil, enables the mesh gateway, so downstream clients can reach dmsg
	// and skynet names (pkg/vpnrouter/meshgw).
	MeshDial meshgw.MeshDial

	// MeshGatewayCIDR is the private range the mesh gateway leases synthetic IPs
	// from. Empty defaults to defaultMeshGatewayCIDR. Ignored when MeshDial nil.
	MeshGatewayCIDR string

	// MeshAliases maps friendly names to PKs for `<alias>.dmsg`. May be nil, and is ignored
	// when MeshDial is nil.
	MeshAliases map[string]cipher.PubKey

	// MeshTLSMinter enables TLS-MITM for mesh HTTPS, so LAN clients must trust its CA. It is
	// ignored when MeshDial is nil.
	MeshTLSMinter skynetca.LeafMinter
}

// defaultMeshGatewayCIDR is the synthetic-IP pool for the mesh gateway — a slice
// of shared/CGNAT space unlikely to collide with a downstream LAN.
const defaultMeshGatewayCIDR = "100.64.0.0/16"

// WiFiConfig configures the hostapd access point for the WiFi-out variant.
type WiFiConfig struct {
	SSID string
	// Passphrase is the WPA2 key (8 to 63 chars). Empty means an open network, which needs
	// AllowOpen.
	Passphrase string
	// Band is "2.4" or "5". Selects hostapd hw_mode (g / a).
	Band string
	// Channel is the 802.11 channel. 0 = a sensible default for the band
	// (channel 6 on 2.4 GHz, 36 on 5 GHz).
	Channel int
	// CountryCode is the regulatory domain (e.g. "US"). Empty = "US".
	CountryCode string
	// AllowOpen permits an empty Passphrase (open network) without erroring.
	AllowOpen bool
}

// defaultLeaseTime is the DHCP lease used when RouterConfig.LeaseTime is empty.
const defaultLeaseTime = "12h"

// hwMode maps a band to a hostapd hw_mode letter.
func (w WiFiConfig) hwMode() string {
	if strings.HasPrefix(w.Band, "5") {
		return "a"
	}
	return "g"
}

// channel returns the configured channel or a per-band default.
func (w WiFiConfig) channel() int {
	if w.Channel != 0 {
		return w.Channel
	}
	if w.hwMode() == "a" {
		return 36
	}
	return 6
}

func (w WiFiConfig) countryCode() string {
	if w.CountryCode == "" {
		return "US"
	}
	return w.CountryCode
}

// withDefaults returns a copy of c with zero-value fields filled in from Subnet.
func (c RouterConfig) withDefaults() RouterConfig {
	if c.LeaseTime == "" {
		c.LeaseTime = defaultLeaseTime
	}
	if c.DNS == nil {
		c.DNS = c.Gateway
	}
	if c.Subnet != nil {
		if c.DHCPStart == nil {
			c.DHCPStart = nthHost(c.Subnet, 10)
		}
		if c.DHCPEnd == nil {
			c.DHCPEnd = nthHost(c.Subnet, 254)
		}
	}
	if c.MeshDial != nil && c.MeshGatewayCIDR == "" {
		c.MeshGatewayCIDR = defaultMeshGatewayCIDR
	}
	return c
}

// validate checks the config is internally consistent before any system state
// is touched.
func (c RouterConfig) validate() error {
	if c.LANInterface == "" {
		return fmt.Errorf("vpn-router: LAN interface is required")
	}
	if c.Gateway == nil {
		return fmt.Errorf("vpn-router: gateway IP is required")
	}
	if c.Subnet == nil {
		return fmt.Errorf("vpn-router: subnet is required")
	}
	if !c.Subnet.Contains(c.Gateway) {
		return fmt.Errorf("vpn-router: gateway %s is not inside subnet %s", c.Gateway, c.Subnet)
	}
	if c.DHCPStart != nil && !c.Subnet.Contains(c.DHCPStart) {
		return fmt.Errorf("vpn-router: DHCP start %s is not inside subnet %s", c.DHCPStart, c.Subnet)
	}
	if c.DHCPEnd != nil && !c.Subnet.Contains(c.DHCPEnd) {
		return fmt.Errorf("vpn-router: DHCP end %s is not inside subnet %s", c.DHCPEnd, c.Subnet)
	}
	if c.WiFi != nil {
		if c.WiFi.SSID == "" {
			return fmt.Errorf("vpn-router: WiFi SSID is required for the WiFi-out variant")
		}
		if c.WiFi.Passphrase == "" && !c.WiFi.AllowOpen {
			return fmt.Errorf("vpn-router: WiFi passphrase is empty; set one (8–63 chars) or explicitly allow an open network")
		}
		if l := len(c.WiFi.Passphrase); c.WiFi.Passphrase != "" && (l < 8 || l > 63) {
			return fmt.Errorf("vpn-router: WiFi passphrase must be 8–63 chars (got %d)", l)
		}
		if b := c.WiFi.Band; b != "" && !strings.HasPrefix(b, "2") && !strings.HasPrefix(b, "5") {
			return fmt.Errorf("vpn-router: WiFi band must be \"2.4\" or \"5\" (got %q)", b)
		}
	}
	return nil
}

// HostapdConf renders the hostapd configuration for the WiFi-out variant. It is
// pure (no I/O). iface is the wireless interface the AP runs on.
func (w WiFiConfig) HostapdConf(iface string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# generated by skywire vpn-router — hostapd AP on %s\n", iface)
	fmt.Fprintf(&b, "interface=%s\n", iface)
	fmt.Fprintf(&b, "driver=nl80211\n")
	fmt.Fprintf(&b, "ssid=%s\n", w.SSID)
	fmt.Fprintf(&b, "country_code=%s\n", w.countryCode())
	fmt.Fprintf(&b, "hw_mode=%s\n", w.hwMode())
	fmt.Fprintf(&b, "channel=%d\n", w.channel())
	fmt.Fprintf(&b, "ieee80211n=1\n")
	fmt.Fprintf(&b, "wmm_enabled=1\n")
	fmt.Fprintf(&b, "auth_algs=1\n")
	fmt.Fprintf(&b, "macaddr_acl=0\n")
	if w.Passphrase == "" {
		// Open network (AllowOpen was set): no WPA block.
		fmt.Fprintf(&b, "# open network — no passphrase\n")
		return b.String()
	}
	fmt.Fprintf(&b, "wpa=2\n")
	fmt.Fprintf(&b, "wpa_key_mgmt=WPA-PSK\n")
	fmt.Fprintf(&b, "rsn_pairwise=CCMP\n")
	fmt.Fprintf(&b, "wpa_passphrase=%s\n", w.Passphrase)
	return b.String()
}

// nthHost returns the n-th host address of subnet (1-based), or nil if it overflows.
func nthHost(subnet *net.IPNet, n int) net.IP {
	base := subnet.IP.To4()
	if base == nil {
		return nil
	}
	v := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	v += uint32(n) //nolint:gosec // n is a small positive constant
	ip := net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
	if !subnet.Contains(ip) {
		return nil
	}
	return ip
}
