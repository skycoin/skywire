//go:build !js

// Package dmsgc pkg/dmsg/dmsgc/dmsgc_native.go c2-net-dmsg
package dmsgc

// browserRelayOnly is false natively, so server sessions and the discovery entry are kept.
// See dmsgc_js.go.
const browserRelayOnly = false
