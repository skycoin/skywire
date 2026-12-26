// Package router pkg/router/route_group_dialer.go c2-net-routing
package router

import (
	"context"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

//go:generate mockery --name RouteGroupDialer --case underscore --inpackage

// RouteGroupDialer is an interface for RouteGroup dialers. It is in this untagged file so
// Config compiles under TinyGo js/wasm, where NewSetupNodeDialer() returns a stub.
type RouteGroupDialer interface {
	Dial(
		ctx context.Context,
		log *logging.Logger,
		dmsgC *dmsg.Client,
		setupNodes []cipher.PubKey,
		req routing.BidirectionalRoute,
	) (routing.EdgeRules, cipher.PubKey, error) // Returns rules and the connected setup node PK
}

// forceLegacyCtxKey marks a dial that skips the cascade and uses the setup-node path. It is
// a context value so DialRoutes can set it mid-retry without changing RouteGroupDialer.
type forceLegacyCtxKey struct{}

// WithForceLegacyRouteSetup makes a cascade-capable dialer use the setup-node path. A
// destination without cascade setup rejects cascade routes and the dial fails.
func WithForceLegacyRouteSetup(ctx context.Context) context.Context {
	return context.WithValue(ctx, forceLegacyCtxKey{}, true)
}

// forceLegacyRouteSetup reports whether ctx requests the classic setup-node
// path (see WithForceLegacyRouteSetup).
func forceLegacyRouteSetup(ctx context.Context) bool {
	v, _ := ctx.Value(forceLegacyCtxKey{}).(bool)
	return v
}
