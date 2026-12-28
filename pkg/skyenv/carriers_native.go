//go:build !js

// Package skyenv pkg/skyenv/carriers_native.go c0-com-env
package skyenv

// DefaultDmsgCarriers is the platform default for dmsg.carriers in
// freshly generated configs. Nil on native platforms: the dmsg
// client's own carrier preference applies.
var DefaultDmsgCarriers []string

// DefaultHypervisorHTTPAddr is the platform default bind address for
// the hypervisor web UI. Loopback only: the UI controls every managed visor,
// shells included. HVHTTPADDR=':8000' serves it on the LAN.
const DefaultHypervisorHTTPAddr = "127.0.0.1:8000"
