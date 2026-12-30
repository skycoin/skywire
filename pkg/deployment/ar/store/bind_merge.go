// Package store pkg/deployment/ar/store/bind_merge.go c3-net-discovery
package store

import "github.com/skycoin/skywire/pkg/transport/network/addrresolver"

// keepOtherFamily fills the IP family a bind does not carry from the stored record, as the
// two families can be bound apart. A declared IPv6 the visor no longer declares is dropped.
func keepOtherFamily(bind *addrresolver.VisorData, stored addrresolver.VisorData) {
	if bind.RemoteAddr == "" {
		bind.RemoteAddr = stored.RemoteAddr
	}
	withdrawn := stored.PublicIPv6 != "" && stored.RemoteAddrV6 == stored.PublicIPv6 && bind.PublicIPv6 == ""
	if bind.RemoteAddrV6 == "" && !withdrawn {
		bind.RemoteAddrV6 = stored.RemoteAddrV6
	}
}
