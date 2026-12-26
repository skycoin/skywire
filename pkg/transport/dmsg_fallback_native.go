//go:build !js

// Package transport pkg/transport/dmsg_fallback_native.go c2-net-transport
package transport

// DmsgRelayFallback allows a DMSG transport when every direct type failed, which keeps routes
// alive behind hard NATs. dmsg_fallback_js.go says why browsers do not.
const DmsgRelayFallback = true
