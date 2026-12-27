//go:build js

// Package vpn pkg/vpn/tun_device_js.go c3-app-vpn
//
// On js/wasm the TUN device is the gVisor netstack (netstack_tun.go), with no device node
// or privileges.
package vpn

func newTUNDevice() (TUNDevice, error) {
	return newNetstackTUN()
}
