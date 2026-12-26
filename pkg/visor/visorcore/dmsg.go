// Package visorcore pkg/visor/visorcore/dmsg.go c3-vis-core
package visorcore

import (
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

// DmsgServicePKs returns the direct-client service PKs, which must be seeded into the dmsg
// cache or dials 404. Route-setup nodes are left to the caller.
func DmsgServicePKs(svc Services) cipher.PubKeys {
	dmsgURLs := []string{
		svc.DmsgDiscoveryDmsg,
		svc.TransportDiscoveryDmsg,
		svc.AddressResolverDmsg,
		svc.RouteFinderDmsg,
		svc.ServiceDiscoveryDmsg,
		svc.ConfDmsg,
		svc.RewardSystemDmsg,
	}
	var pks cipher.PubKeys
	for _, rawURL := range dmsgURLs {
		if rawURL == "" {
			continue
		}
		trimmed := rawURL
		if len(trimmed) > 7 && trimmed[:7] == "dmsg://" {
			trimmed = trimmed[7:]
		}
		var addr dmsg.Addr
		if err := addr.Set(trimmed); err != nil {
			continue
		}
		pks = append(pks, addr.PK)
	}
	return pks
}
