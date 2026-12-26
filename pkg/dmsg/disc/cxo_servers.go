// Package disc pkg/dmsg/disc/cxo_servers.go c1-net-dmsg
package disc

import "context"

// ServersFunc lists the registered dmsg servers from a copy the caller holds,
// or reports false to have the discovery asked instead.
type ServersFunc func(ctx context.Context) ([]*Entry, bool)

type cxoServersClient struct {
	APIClient
	servers ServersFunc
}

// NewCXOServersClient answers AllServers from servers and uses primary for everything else,
// including when servers has no answer.
func NewCXOServersClient(primary APIClient, servers ServersFunc) APIClient {
	if servers == nil {
		return primary
	}
	return &cxoServersClient{APIClient: primary, servers: servers}
}

func (c *cxoServersClient) AllServers(ctx context.Context) ([]*Entry, error) {
	if entries, ok := c.servers(ctx); ok {
		return entries, nil
	}
	return c.APIClient.AllServers(ctx)
}
