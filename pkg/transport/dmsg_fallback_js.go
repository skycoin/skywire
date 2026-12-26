//go:build js

// Package transport pkg/transport/dmsg_fallback_js.go c2-net-transport
package transport

// DmsgRelayFallback is off in browsers, where every on-demand dial leaked another dmsg
// transport. Routes use the tab's other transports or the host's graph.
const DmsgRelayFallback = false
