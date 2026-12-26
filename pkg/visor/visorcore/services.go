// Package visorcore pkg/visor/visorcore/services.go c3-vis-core
// Package shared by native and wasm visors. It must NOT import pkg/visor, which does not
// compile under js/wasm. See docs/visor-core-convergence.md.
package visorcore

import (
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Services is the resolved deployment endpoints, dmsg and HTTP, produced only by
// ResolveServices so both shells cannot drift.
type Services struct {
	// dmsg
	DmsgServers       []deployment.DmsgServerEntry // seed/embedded server set
	DmsgDiscovery     string                       // clearnet dmsg-discovery (native)
	DmsgDiscoveryDmsg string                       // dmsg://… dmsg-discovery (browser / dmsg-only)
	// transport discovery
	TransportDiscovery     string
	TransportDiscoveryDmsg string
	// address resolver
	AddressResolver     string
	AddressResolverDmsg string
	// routing
	RouteFinder     string
	RouteFinderDmsg string
	RouteSetupNodes []cipher.PubKey
	// TransportSetupNodes are the only PKs that may add or remove transports through dmsg port
	// 47.
	TransportSetupNodes []cipher.PubKey
	MinHops             uint16
	// service discovery
	ServiceDiscovery     string
	ServiceDiscoveryDmsg string
	// config-bootstrap service
	Conf     string
	ConfDmsg string
	// Uptime tracker and reward system. The reward dmsg URL powers the "rewards" resolver alias
	// (reward.dmsg, rewards.dmsg).
	RewardSystem     string
	RewardSystemDmsg string
	// misc
	StunServers []string
	GeoIP       string // HTTP-only (dmsg doesn't preserve client IP); no config override
}

func pick(override, fallback string) string {
	if override != "" {
		return override
	}
	return fallback
}

// ResolveServices merges operator config (nil for browser) over deployment.Prod. MinHops
// defaults to 1, since the router treats 0 as "routing disabled".
func ResolveServices(v1 *visorconfig.V1) Services {
	d := deployment.Prod
	s := Services{
		DmsgServers:            d.DmsgServers,
		DmsgDiscovery:          d.DmsgDiscovery,
		DmsgDiscoveryDmsg:      d.DmsgDiscoveryDmsg,
		TransportDiscovery:     d.TransportDiscovery,
		TransportDiscoveryDmsg: d.TransportDiscoveryDmsg,
		AddressResolver:        d.AddressResolver,
		AddressResolverDmsg:    d.AddressResolverDmsg,
		RouteFinder:            d.RouteFinder,
		RouteFinderDmsg:        d.RouteFinderDmsg,
		RouteSetupNodes:        d.RouteSetupNodes,
		TransportSetupNodes:    d.TransportSetupPKs,
		MinHops:                1,
		ServiceDiscovery:       d.ServiceDiscovery,
		ServiceDiscoveryDmsg:   d.ServiceDiscoveryDmsg,
		// Conf has no clearnet deployment default (deployment is dmsg-only for the
		// config-bootstrap service); a v1.ConfService override below still applies.
		ConfDmsg:         d.ConfDmsg,
		RewardSystem:     d.RewardSystem,
		RewardSystemDmsg: d.RewardSystemDmsg,
		StunServers:      d.StunServers,
		GeoIP:            d.GeoIP,
	}
	if v1 == nil {
		return s
	}
	if v1.Dmsg != nil {
		s.DmsgDiscovery = pick(v1.Dmsg.Discovery, s.DmsgDiscovery)
		s.DmsgDiscoveryDmsg = pick(v1.Dmsg.DiscoveryDmsg, s.DmsgDiscoveryDmsg)
		// NOTE: a v1.Dmsg.Servers override (type-mapped to DmsgServerEntry) is a
		// follow-up; the browser seeds from the deployment set today.
	}
	if v1.Transport != nil {
		s.TransportDiscovery = pick(v1.Transport.Discovery, s.TransportDiscovery)
		s.TransportDiscoveryDmsg = pick(v1.Transport.DiscoveryDmsg, s.TransportDiscoveryDmsg)
		s.AddressResolver = pick(v1.Transport.AddressResolver, s.AddressResolver)
		s.AddressResolverDmsg = pick(v1.Transport.AddressResolverDmsg, s.AddressResolverDmsg)
		if pks := v1.EffectiveTransportSetupPKs(); len(pks) > 0 {
			s.TransportSetupNodes = pks
		}
	}
	if v1.Routing != nil {
		s.RouteFinder = pick(v1.Routing.RouteFinder, s.RouteFinder)
		s.RouteFinderDmsg = pick(v1.Routing.RouteFinderDmsg, s.RouteFinderDmsg)
		if len(v1.Routing.RouteSetupNodes) > 0 || len(v1.Routing.UserRouteSetupNodes) > 0 {
			s.RouteSetupNodes = v1.EffectiveRouteSetupNodes()
		}
		if v1.Routing.MinHops > 0 {
			s.MinHops = v1.Routing.MinHops
		}
	}
	if v1.Launcher != nil {
		s.ServiceDiscovery = pick(v1.Launcher.ServiceDisc, s.ServiceDiscovery)
		s.ServiceDiscoveryDmsg = pick(v1.Launcher.ServiceDiscDmsg, s.ServiceDiscoveryDmsg)
	}
	s.Conf = pick(v1.ConfService, s.Conf)
	s.ConfDmsg = pick(v1.ConfServiceDmsg, s.ConfDmsg)
	// Reward system fields are top-level (not a sub-block).
	s.RewardSystem = pick(v1.RewardSystem, s.RewardSystem)
	s.RewardSystemDmsg = pick(v1.RewardSystemDmsg, s.RewardSystemDmsg)
	if len(v1.StunServers) > 0 {
		s.StunServers = v1.StunServers
	}
	return s
}
