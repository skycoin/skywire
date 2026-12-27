// Package sysfeed pkg/cxo/sysfeed/sysfeed.go c2-net-cxo
//
// Names of a visor's leaves on its system feed (dmsg port 50), used by services in TPD's
// process (transport.LabelSysFeed). See docs/design/cxo-one-feed-per-visor.md.
package sysfeed

import "strings"

// Prefix starts every registration leaf on the system feed.
const Prefix = "reg."

// Prefixes of each service's leaves. A leaf is the prefix plus the name on the service's
// own feed, so "entry" on the dmsg discovery feed is "reg.dmsgd.entry" here.
const (
	DmsgdPrefix = Prefix + "dmsgd."
	ARPrefix    = Prefix + "ar."
	SDPrefix    = Prefix + "sd."
)

// Names of the services, the JSON names of their fields in the deployment's
// services config.
const (
	DmsgDiscovery    = "dmsg_discovery"
	AddressResolver  = "address_resolver"
	ServiceDiscovery = "service_discovery"
)

// PrefixOf returns the leaf prefix of the named service, or "".
func PrefixOf(service string) string {
	switch service {
	case DmsgDiscovery:
		return DmsgdPrefix
	case AddressResolver:
		return ARPrefix
	case ServiceDiscovery:
		return SDPrefix
	}
	return ""
}

// Registration reports whether a top-level leaf name is a registration leaf.
func Registration(name string) bool { return strings.HasPrefix(name, Prefix) }
