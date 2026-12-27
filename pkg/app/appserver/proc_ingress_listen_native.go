//go:build !js

// Package appserver pkg/app/appserver/proc_ingress_listen_native.go c2-vis-appsvc
package appserver

import (
	"net"
)

// listenIngress opens the TCP listener that external apps dial. In-process apps use
// net.Pipe instead.
func listenIngress(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}
