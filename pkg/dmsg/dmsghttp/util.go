// Package dmsghttp pkg/dmsg/dmsghttp/util.go c1-net-dmsg
package dmsghttp

import (
	"context"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// GetServers is used to get all the available servers from the dmsg-discovery.
func GetServers(ctx context.Context, dmsgDisc string, dmsgServerType string, log *logging.Logger) (entries []*disc.Entry) {
	dmsgclient := disc.NewHTTP(dmsgDisc, &http.Client{Timeout: 30 * time.Second}, log)
	ticker := time.NewTicker(time.Second * 10)
	defer ticker.Stop()
	for {
		servers, err := dmsgclient.AllServers(ctx)
		if err != nil {
			log.WithError(err).Error("Error getting dmsg-servers, retrying...")
			select {
			case <-ctx.Done():
				return []*disc.Entry{}
			case <-ticker.C:
				continue
			}
		}
		if dmsgServerType != "" {
			var filteredServers []*disc.Entry
			for _, server := range servers {
				if server.Server != nil && server.Server.ServerType == dmsgServerType {
					filteredServers = append(filteredServers, server)
				}
			}
			servers = filteredServers
		}
		if len(servers) > 0 {
			return servers
		}
		log.Warn("No dmsg-servers found, retrying...")
		select {
		case <-ctx.Done():
			return []*disc.Entry{}
		case <-ticker.C:
			continue
		}
	}
}
