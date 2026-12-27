// Package vpn pkg/vpn/client_embed.go c3-app-vpn
//
// In-process VPN client for embedders such as the wasm visor. It skips env and app RPC
// (NewClientEmbedded), and ServeConn runs one session over a dialed conn.
package vpn

import "net"

// NewClientEmbedded builds a Client with no app environment, app RPC or direct routes.
// The embedder must manage its own underlay reachability.
func NewClientEmbedded(cfg ClientConfig) *Client {
	c := &Client{
		cfg:    cfg,
		log:    cfg.Log,
		closeC: make(chan struct{}),
	}
	c.initDirectRoutes()
	return c
}

// ServeConn runs one VPN session over a dialed conn until it ends. The TUN persists, so
// an embedder may re-dial and call it again.
func (c *Client) ServeConn(conn net.Conn) error {
	return c.serveConn(conn)
}
