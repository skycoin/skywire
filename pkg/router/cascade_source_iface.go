// Package router pkg/router/cascade_source_iface.go c2-net-routing
package router

import "github.com/skycoin/skywire/pkg/routing"

// Optional source-cascade interfaces of RouteGroupDialer. They are untagged because the
// TinyGo stub implements none, and router_serve.go then skips the wiring.

// cascadeSourceProvider is a dialer that owns a source-side CascadeBuilder, so the router
// can share its ack registry with the CascadeHandler.
type cascadeSourceProvider interface {
	CascadeAckRegistry() *ackRegistry
}

// cascadeOriginSetter is a dialer that drives source cascade. It gets the CascadeHandler at
// Serve time to consume its own outermost layer.
type cascadeOriginSetter interface {
	SetCascadeOrigin(p cascadeOriginProcessor)
}

// cascadeOriginProcessor consumes the source-addressed outermost layer of a
// cascade and returns the collected ACK. Implemented by *CascadeHandler.
type cascadeOriginProcessor interface {
	ProcessLocalOrigin(payload []byte) (*routing.CascadeAck, error)
}
