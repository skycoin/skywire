//go:build js

// Package visor pkg/visor/autoconnect_wsgate_js.go c3-vis-core
package visor

import "syscall/js"

// wsPageAllowed reports whether ws:// can be dialed, false on HTTPS pages where it is
// blocked as mixed content.
func wsPageAllowed() bool {
	loc := js.Global().Get("location")
	if !loc.Truthy() {
		return true
	}
	return loc.Get("protocol").String() != "https:"
}
