// Package visorcore pkg/visor/visorcore/router.go c3-vis-core
package visorcore

import (
	"context"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// RouterDeps is BuildRouter's platform-neutral input, with platform pieces built by the
// caller. Zero native-only fields are correct for a browser edge.
type RouterDeps struct {
	DmsgC            *dmsg.Client
	PubKey           cipher.PubKey
	SecKey           cipher.SecKey
	TransportManager *transport.Manager
	RouteFinder      rfclient.Client
	// PreferLocalRouteTo is router.Config.PreferLocalRouteTo: try a local
	// route to dst before the route finder (a hypervisor's attached visors).
	PreferLocalRouteTo    func(dst cipher.PubKey) bool
	RouteGroupDialer      router.RouteGroupDialer
	SetupNodes            []cipher.PubKey
	MinHops               uint16
	ExcludeTransportTypes []string
	// NoTransit refuses to act as an intermediate hop on another visor's route
	// (visorconfig.Routing.NoTransit).
	NoTransit          bool
	ParallelRouteSetup int
	AwaitSetupListener *dmsg.Listener
	Logger             *logging.Logger
	MasterLogger       *logging.MasterLogger

	AppLookup       func(routing.Port) (string, bool)
	DialHook        router.DialHook
	RulesGCInterval time.Duration
	SetupHooks      []router.RouteSetupHook

	// PolicyOnControlPorts opts the routing policy back in for control ports (default off). See
	// router.Config.PolicyOnControlPorts.
	PolicyOnControlPorts bool

	// MuxFEC advertises CapFEC on mux route groups (repair frames striped
	// alongside data). Seeded from Routing.MuxFEC; off by default.
	MuxFEC bool

	// ExcludeSameLANHops (default on) drops same-LAN peers as intermediates. SelfPublicIP feeds
	// the NAT-hairpin check and is nil until STUN resolves.
	ExcludeSameLANHops bool
	SelfPublicIP       func() net.IP
}

// BuildRouter builds router.Config, creates the router and serves it under serveCtx,
// returning Serve's error. One place keeps both visors in step.
func BuildRouter(serveCtx context.Context, deps RouterDeps) (router.Router, error) {
	rConf := &router.Config{
		Logger:                deps.Logger,
		MasterLogger:          deps.MasterLogger,
		PubKey:                deps.PubKey,
		SecKey:                deps.SecKey,
		TransportManager:      deps.TransportManager,
		RouteFinder:           deps.RouteFinder,
		PreferLocalRouteTo:    deps.PreferLocalRouteTo,
		RouteGroupDialer:      deps.RouteGroupDialer,
		SetupNodes:            deps.SetupNodes,
		MinHops:               deps.MinHops,
		ExcludeTransportTypes: deps.ExcludeTransportTypes,
		NoTransit:             deps.NoTransit,
		ParallelRouteSetup:    deps.ParallelRouteSetup,
		AwaitSetupListener:    deps.AwaitSetupListener,
		AppLookup:             deps.AppLookup,
		DialHook:              deps.DialHook,
		PolicyOnControlPorts:  deps.PolicyOnControlPorts,
		RulesGCInterval:       deps.RulesGCInterval,
		MuxFEC:                deps.MuxFEC,
		ExcludeSameLANHops:    deps.ExcludeSameLANHops,
		SelfPublicIP:          deps.SelfPublicIP,
	}
	r, err := router.New(deps.DmsgC, rConf, deps.SetupHooks)
	if err != nil {
		return nil, err
	}
	if err := r.Serve(serveCtx); err != nil {
		return nil, err
	}
	return r, nil
}
