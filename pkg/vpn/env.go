// Package vpn pkg/vpn/env.go c3-app-vpn
package vpn

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcurl"
)

const (
	// DmsgAddrsCountEnvKey is env arg holding Dmsg servers count.
	DmsgAddrsCountEnvKey = "DMSG_SRV_COUNT"
	// DmsgAddrEnvPrefix is prefix for each env arg holding Dmsg server address.
	DmsgAddrEnvPrefix = "ADDR_DMSG_SRV_"

	// DmsgDiscAddrEnvKey is env arg holding Dmsg discovery address.
	DmsgDiscAddrEnvKey = "ADDR_DMSG_DISC"
	// TPDiscAddrEnvKey is env arg holding TP discovery address.
	TPDiscAddrEnvKey = "ADDR_TP_DISC"
	// AddressResolverAddrEnvKey is env arg holding address resolver address.
	AddressResolverAddrEnvKey = "ADDR_ADDRESS_RESOLVER"
	// RFAddrEnvKey is env arg holding RF address.
	RFAddrEnvKey = "ADDR_RF"

	// STCPTableLenEnvKey is env arg holding Stcp table length.
	STCPTableLenEnvKey = "STCP_TABLE_LEN"
	// STCPKeyEnvPrefix is prefix for each env arg holding Skywire-TCP entity key.
	STCPKeyEnvPrefix = "STCP_TABLE_KEY_"
	// STCPValueEnvPrefix is prefix for each env arg holding Skywire-TCP entity value.
	STCPValueEnvPrefix = "STCP_TABLE_"

	// TPRemoteIPsLenEnvKey is env arg holding TP remote IPs length.
	TPRemoteIPsLenEnvKey = "TP_REMOTE_IPS_LEN"
	// TPRemoteIPsEnvPrefix is prefix for each env arg holding TP remote IP.
	TPRemoteIPsEnvPrefix = "ADDR_TP_REMOTE_"
)

// DirectRoutesEnvConfig contains all the addresses which need to be communicated directly,
// not through the VPN service.
type DirectRoutesEnvConfig struct {
	DmsgDiscovery   string
	DmsgServers     []string
	TPDiscovery     string
	RF              string
	AddressResolver string
	TPRemoteIPs     []string
	STCPTable       map[cipher.PubKey]string
}

// AppEnvArgs forms env args to pass to the app process.
func AppEnvArgs(config DirectRoutesEnvConfig) map[string]string {
	envs := make(map[string]string)

	if config.DmsgDiscovery != "" {
		envs[DmsgDiscAddrEnvKey] = config.DmsgDiscovery
	}

	if config.TPDiscovery != "" {
		envs[TPDiscAddrEnvKey] = config.TPDiscovery
	}

	if config.AddressResolver != "" {
		envs[AddressResolverAddrEnvKey] = config.AddressResolver
	}

	if config.RF != "" {
		envs[RFAddrEnvKey] = config.RF
	}

	if len(config.STCPTable) != 0 {
		envs[STCPTableLenEnvKey] = strconv.FormatInt(int64(len(config.STCPTable)), 10)

		itemIdx := 0
		for k, v := range config.STCPTable {
			envs[STCPKeyEnvPrefix+strconv.FormatInt(int64(itemIdx), 10)] = k.String()
			envs[STCPValueEnvPrefix+k.String()] = v
			itemIdx++
		}
	}

	if len(config.DmsgServers) != 0 {
		envs[DmsgAddrsCountEnvKey] = strconv.FormatInt(int64(len(config.DmsgServers)), 10)

		for i := range config.DmsgServers {
			envs[DmsgAddrEnvPrefix+strconv.FormatInt(int64(i), 10)] = config.DmsgServers[i]
		}
	}

	if len(config.TPRemoteIPs) != 0 {
		envs[TPRemoteIPsLenEnvKey] = strconv.FormatInt(int64(len(config.TPRemoteIPs)), 10)

		for i := range config.TPRemoteIPs {
			envs[TPRemoteIPsEnvPrefix+strconv.FormatInt(int64(i), 10)] = config.TPRemoteIPs[i]
		}
	}

	return envs
}

// IPFromEnv gets IP address from the env arg `key`. Env value may be one of:
// - full URL with port;
// - full URL without port;
// - domain with port;
// - domain without port;
// - IP with port;
// - IP without port.
// In case domain is provided instead of an IP address, a DNS lookup is also
// performed to resolve the actual IP address
func IPFromEnv(key string) (netip.Addr, bool, error) {
	return ParseIP(os.Getenv(key))
}

// ParseIP parses IP string `addr`. `addr` may be on of:
// - full URL with port;
// - full URL without port;
// - domain with port;
// - domain without port;
// - IP with port;
// - IP without port.
// - dmshhttp url with port;
// - dmshhttp url without port.
// In case domain is provided instead of an IP address, a DNS lookup is also
// performed to resolve the actual IP address
func ParseIP(addr string) (netip.Addr, bool, error) {
	if addr == "" {
		return netip.Addr{}, false, nil
	}
	var url dmsgcurl.URL

	// in case dmsghttp url is provided
	err := url.Fill(addr)
	if url.Scheme == "dmsg" {
		if err != nil {
			return netip.Addr{}, false, err
		}
		return netip.Addr{}, true, nil
	}

	// in case whole URL is passed with the scheme
	if strings.Contains(addr, "://") {
		url, err := url.Parse(addr)
		if err == nil {
			addr = url.Host
		}
	}

	// filter out port if it exists, keeping a bare or bracketed IPv6 address whole
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	} else {
		addr = strings.Trim(addr, "[]")
	}

	if ip, err := netip.ParseAddr(addr); err == nil {
		return ip.Unmap(), true, nil
	}

	// got domain instead of IP, need to resolve
	ips, err := lookupIP(addr)
	if err != nil {
		return netip.Addr{}, false, err
	}
	if len(ips) == 0 {
		return netip.Addr{}, false, fmt.Errorf("error resolving IPs of %s", addr)
	}

	// initially take just the first one
	return ips[0], true, nil
}
