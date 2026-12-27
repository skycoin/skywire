//go:build js

// Package appserver pkg/app/appserver/proc_ingress_listen_tinygo.go c2-vis-appsvc
package appserver

import (
	"net"
)

// listenIngress returns no listener on TinyGo js/wasm, which cannot net.Listen. Callers
// guard the nil listener.
func listenIngress(_ string) (net.Listener, error) {
	return nil, nil
}
