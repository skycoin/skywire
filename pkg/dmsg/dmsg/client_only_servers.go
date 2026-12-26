// Package dmsg pkg/dmsg/dmsg/client_only_servers.go c1-net-dmsg
package dmsg

import (
	"errors"
	"strings"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// ErrServerNotListed is returned for a dial to a server outside Config.OnlyServers.
var ErrServerNotListed = errors.New("dmsg server is not in the list of servers this client may use")

// listedServer returns the listed entry under Config.OnlyServers, so discovery addresses are
// never dialed. Skynet relays open no connection and pass.
func (ce *Client) listedServer(entry *disc.Entry) (*disc.Entry, error) {
	if ce.conf.OnlyServers == nil || entry == nil {
		return entry, nil
	}
	if entry.Server != nil && strings.HasPrefix(entry.Server.Address, SkynetScheme) {
		return entry, nil
	}
	for _, e := range ce.conf.OnlyServers {
		if e != nil && e.Server != nil && e.Static == entry.Static {
			return e, nil
		}
	}
	return nil, ErrServerNotListed
}
