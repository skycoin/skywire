// Package visorconfig pkg/visor/visorconfig/deployment_services.go c3-vis-core
package visorconfig

import (
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
)

// ApplyDeploymentServices updates deployment-managed fields and returns changed names.
// Operator values are kept, route_setup_nodes and transport_setup replaced. prev may be nil.
func (v1 *V1) ApplyDeploymentServices(next, prev *Services) []string {
	if next == nil {
		return nil
	}
	if prev == nil {
		prev = &Services{}
	}
	emb := &deployment.Prod

	v1.mu.Lock()
	defer v1.mu.Unlock()

	var changed []string
	str := func(name string, cur *string, nextV, prevV, embV string) {
		if nextV == "" {
			return
		}
		eff := *cur
		if eff == "" {
			eff = embV
		}
		if eff == nextV {
			return
		}
		if *cur == "" || *cur == prevV || *cur == embV {
			*cur = nextV
			changed = append(changed, name)
		}
	}
	keys := func(name string, cur *[]cipher.PubKey, nextV []cipher.PubKey) {
		if len(nextV) == 0 || sameKeys(*cur, nextV) {
			return
		}
		*cur = nextV
		changed = append(changed, name)
	}

	if d := v1.Dmsg; d != nil {
		str("dmsg.discovery", &d.Discovery, next.DmsgDiscovery, prev.DmsgDiscovery, emb.DmsgDiscovery)
		str("dmsg.discovery_dmsg", &d.DiscoveryDmsg, next.DmsgDiscoveryDmsg, prev.DmsgDiscoveryDmsg, emb.DmsgDiscoveryDmsg)
	}
	if t := v1.Transport; t != nil {
		str("transport.discovery", &t.Discovery, next.TransportDiscovery, prev.TransportDiscovery, emb.TransportDiscovery)
		str("transport.discovery_dmsg", &t.DiscoveryDmsg, next.TransportDiscoveryDmsg, prev.TransportDiscoveryDmsg, emb.TransportDiscoveryDmsg)
		str("transport.address_resolver", &t.AddressResolver, next.AddressResolver, prev.AddressResolver, emb.AddressResolver)
		str("transport.address_resolver_dmsg", &t.AddressResolverDmsg, next.AddressResolverDmsg, prev.AddressResolverDmsg, emb.AddressResolverDmsg)
		keys("transport.transport_setup", &t.TransportSetupPKs, next.TransportSetupPKs)
	}
	if r := v1.Routing; r != nil {
		str("routing.route_finder", &r.RouteFinder, next.RouteFinder, prev.RouteFinder, emb.RouteFinder)
		str("routing.route_finder_dmsg", &r.RouteFinderDmsg, next.RouteFinderDmsg, prev.RouteFinderDmsg, emb.RouteFinderDmsg)
		keys("routing.route_setup_nodes", &r.RouteSetupNodes, next.RouteSetupNodes)
	}
	if l := v1.Launcher; l != nil {
		str("launcher.service_discovery", &l.ServiceDisc, next.ServiceDiscovery, prev.ServiceDiscovery, emb.ServiceDiscovery)
		str("launcher.service_discovery_dmsg", &l.ServiceDiscDmsg, next.ServiceDiscoveryDmsg, prev.ServiceDiscoveryDmsg, emb.ServiceDiscoveryDmsg)
	}
	str("reward_system", &v1.RewardSystem, next.RewardSystem, prev.RewardSystem, emb.RewardSystem)
	str("reward_system_dmsg", &v1.RewardSystemDmsg, next.RewardSystemDmsg, prev.RewardSystemDmsg, emb.RewardSystemDmsg)
	str("conf_service_dmsg", &v1.ConfServiceDmsg, next.ConfDmsg, prev.ConfDmsg, emb.ConfDmsg)
	str("geoip", &v1.GeoIP, next.GeoIP, prev.GeoIP, emb.GeoIP)

	if len(next.StunServers) > 0 && !sameStrings(v1.StunServers, next.StunServers) &&
		(len(v1.StunServers) == 0 || sameStrings(v1.StunServers, prev.StunServers) ||
			sameStrings(v1.StunServers, emb.StunServers)) {
		v1.StunServers = next.StunServers
		changed = append(changed, "stun_servers")
	}

	if len(next.SurveyWhitelist) > 0 && !sameKeys(v1.SurveyWhitelist, next.SurveyWhitelist) &&
		(len(v1.SurveyWhitelist) == 0 || sameKeys(v1.SurveyWhitelist, prev.SurveyWhitelist) ||
			sameKeys(v1.SurveyWhitelist, emb.SurveyWhitelist)) {
		v1.SurveyWhitelist = next.SurveyWhitelist
		changed = append(changed, "survey_whitelist")
	}

	return changed
}

// sameKeys reports whether a and b hold the same set of keys.
func sameKeys(a, b []cipher.PubKey) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[cipher.PubKey]struct{}, len(a))
	for _, k := range a {
		set[k] = struct{}{}
	}
	for _, k := range b {
		if _, ok := set[k]; !ok {
			return false
		}
	}
	return true
}

// sameStrings reports whether a and b hold the same strings in order.
func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
