// Package visorconfig pkg/visor/visorconfig/config.go c3-vis-core
package visorconfig

import (
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	dmsgspec "github.com/skycoin/skywire/pkg/dmsg/dmsgc/spec"
	"github.com/skycoin/skywire/pkg/skyenv"
	tnspec "github.com/skycoin/skywire/pkg/transport/network/spec"
)

const (
	// each dmsg server that is also a visor gets one automatic transport
	dmsgServerTransportsDefault = true
	visorPublicDefault          = false
)

// MakeBaseConfig returns a latest-version config with only enforced fields, used as
// defaults for a missing config or required fields.
func MakeBaseConfig(common *Common, dmsgHTTP bool, services *Services, dmsgHTTPServersList *DmsgHTTPServers) *V1 {
	if services == nil {
		services = &deployment.Prod
	}
	conf := new(V1)
	if common != nil {
		conf.Common = common
	}
	conf.Dmsg = &dmsgspec.DmsgConfig{
		Discovery:            services.DmsgDiscovery,
		SessionsCount:        1,
		Servers:              []*disc.Entry{},
		ConnectedServersType: "all",
		Protocol:             "yamux",
		Carriers:             skyenv.DefaultDmsgCarriers,
	}
	hypervisorAutoconnect := skyenv.HypervisorAutoconnect
	dmsgServerTransports := dmsgServerTransportsDefault
	conf.Transport = &Transport{
		Discovery:             services.TransportDiscovery,
		AddressResolver:       services.AddressResolver,
		PublicAutoconnect:     skyenv.PublicAutoconnect,
		HypervisorAutoconnect: &hypervisorAutoconnect,
		DmsgServerTransports:  &dmsgServerTransports,
		LogStore: &LogStore{
			// "file" log store is now a no-op with a boot warning, so fresh configs use "memory".
			Type:             MemoryLogStore,
			Location:         skyenv.LocalPath + "/" + skyenv.TpLogStore,
			RotationInterval: DefaultLogRotationInterval,
		},
		SudphPort: 0,
		StcprPort: 0,
	}
	conf.Routing = &Routing{
		RouteFinder:        services.RouteFinder,
		RouteSetupNodes:    services.RouteSetupNodes,
		RouteFinderTimeout: DefaultTimeout,
		MinHops:            1,
	}
	conf.Launcher = &Launcher{
		ServiceDisc:   services.ServiceDiscovery,
		Apps:          nil,
		ServerAddr:    skyenv.AppSrvAddr,
		BinPath:       skyenv.AppBinPath,
		DisplayNodeIP: false,
	}
	conf.CLIAddr = skyenv.RPCAddr
	conf.LogLevel = skyenv.LogLevel
	conf.LocalPath = skyenv.LocalPath
	conf.StunServers = services.StunServers
	conf.RewardSystem = services.RewardSystem
	conf.RewardSystemDmsg = services.RewardSystemDmsg
	// Supplement from embedded deployment config if conf service didn't provide them
	if conf.RewardSystem == "" {
		conf.RewardSystem = deployment.Prod.RewardSystem
	}
	if conf.RewardSystemDmsg == "" {
		conf.RewardSystemDmsg = deployment.Prod.RewardSystemDmsg
	}
	conf.ShutdownTimeout = DefaultTimeout

	conf.Pty = &Pty{
		DmsgPort: skyenv.DmsgPtyPort,
		CLINet:   skyenv.DmsgPtyCLINet,
		CLIAddr:  defaultDmsgPtyCLIAddr(),
	}

	conf.STCP = &tnspec.STCPConfig{
		ListeningAddress: skyenv.STCPAddr,
		PKTable:          nil,
	}
	// Initialize log server config (disabled by default - set local_addr to enable)
	conf.LogServer = &LogServer{
		LocalAddr: "", // Empty = disabled. Set to e.g. "localhost:8002" to enable localhost serving
	}
	// Use dmsg urls for services and add dmsg-servers
	if dmsgHTTP {
		if dmsgHTTPServersList != nil {
			conf.Dmsg.Servers = dmsgHTTPServersList.Prod.DMSGServers
			conf.Dmsg.Discovery = dmsgHTTPServersList.Prod.DMSGDiscovery
			conf.Transport.AddressResolver = dmsgHTTPServersList.Prod.AddressResolver
			conf.Transport.Discovery = dmsgHTTPServersList.Prod.TransportDiscovery
			conf.Routing.RouteFinder = dmsgHTTPServersList.Prod.RouteFinder
			conf.Launcher.ServiceDisc = dmsgHTTPServersList.Prod.ServiceDiscovery
		}
	}
	conf.Public = visorPublicDefault
	conf.PublicVisorConfig = &PublicVisorConfig{
		RegistrationTimeout: Duration(skyenv.PublicVisorRegistrationTimeout),
		MaxTransports:       PublicVisorMaxTransports,
	}
	conf.GeoIP = services.GeoIP
	if conf.GeoIP == "" {
		conf.GeoIP = deployment.Prod.GeoIP
	}
	return conf
}

// defaultDmsgPtyCLIAddr is hardcoded to keep config.go wasm-clean. Windows gets the right
// path from `config gen`, which calls pty.DefaultCLIAddr().
func defaultDmsgPtyCLIAddr() string {
	return "/tmp/pty.sock"
}

// DmsgHTTPServers struct use to unmarshal dmsghttp file
type DmsgHTTPServers struct {
	Prod DmsgHTTPServersData `json:"prod"`
}

// DmsgHTTPServersData is a part of DmsgHTTPServers
type DmsgHTTPServersData struct {
	DMSGServers        []*disc.Entry `json:"dmsg_servers"`
	DMSGDiscovery      string        `json:"dmsg_discovery"`
	TransportDiscovery string        `json:"transport_discovery"`
	AddressResolver    string        `json:"address_resolver"`
	RouteFinder        string        `json:"route_finder"`
	ServiceDiscovery   string        `json:"service_discovery"`
}
