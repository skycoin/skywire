//go:build js

// Package skysocks pkg/skysocks/listen_js.go c4-app-proxy
package skysocks

import (
	"net"

	"github.com/0magnet/bottle/vnet"
)

// ReuseListen binds on the page's virtual loopback (github.com/0magnet/bottle vnet), shared
// by the whole tab. vnet frees ports synchronously, so no rebind race.
func ReuseListen(addr string) (net.Listener, error) {
	return vnet.Listen("tcp", addr)
}
