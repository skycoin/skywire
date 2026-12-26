// Package dmsgc pkg/dmsg/dmsgc/dmsgc.go c2-net-dmsg
//
// dmsg configuration. Wire types live in the WASM-clean spec package and are aliased here,
// beside the constructor that needs heavier deps.
package dmsgc

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/skycoin/skywire/pkg/app/appevent"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc/spec"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/logging"
)

// Deployment is one (dmsg-discovery, transit-servers) pair, aliased from dmsgc/spec.
type Deployment = spec.Deployment

// DmsgConfig is the visor's dmsg configuration, aliased from dmsgc/spec.
type DmsgConfig = spec.DmsgConfig

// DmsgServerConfig is the in-process dmsg server block (Dmsg.Server).
type DmsgServerConfig = spec.DmsgServerConfig

// DmsgLocalRelayConfig is the local relay acceptor block (Dmsg.LocalRelay).
type DmsgLocalRelayConfig = spec.DmsgLocalRelayConfig

// lanPriorityDisc prepends LAN servers to discovery results, so public ones are the
// fallback.
type lanPriorityDisc struct {
	disc.APIClient
	lanEntries []*disc.Entry
}

func (d *lanPriorityDisc) AvailableServers(ctx context.Context) ([]*disc.Entry, error) {
	entries, err := d.APIClient.AvailableServers(ctx)
	if err != nil {
		if len(d.lanEntries) > 0 {
			return d.lanEntries, nil
		}
		return nil, err
	}
	return slices.Concat(d.lanEntries, entries), nil
}

func (d *lanPriorityDisc) AllServers(ctx context.Context) ([]*disc.Entry, error) {
	entries, err := d.APIClient.AllServers(ctx)
	if err != nil {
		if len(d.lanEntries) > 0 {
			return d.lanEntries, nil
		}
		return nil, err
	}
	return slices.Concat(d.lanEntries, entries), nil
}

// New builds the visor's single dmsg client, as a second one on the same PK self-evicts.
// Wire httpC.Transport after it returns.
func New(pk cipher.PubKey, sk cipher.SecKey, eb *appevent.Broadcaster, conf *DmsgConfig, httpC *http.Client, directClient disc.APIClient, directOnly bool, masterLogger *logging.MasterLogger) *dmsg.Client {
	primary := conf.Primary()
	dmsgConf := &dmsg.Config{
		MinSessions: primary.SessionsCount,
		Callbacks: &dmsg.ClientCallbacks{
			OnSessionDial: func(network, addr string) error {
				data := appevent.TCPDialData{RemoteNet: network, RemoteAddr: addr}
				event := appevent.NewEvent(appevent.TCPDial, data)
				_ = eb.Broadcast(context.Background(), event) //nolint:errcheck
				// @evanlinjin: An error is not returned here as this will cancel the session dial.
				return nil
			},
			OnSessionDisconnect: func(network, addr string, _ error) {
				data := appevent.TCPCloseData{RemoteNet: network, RemoteAddr: addr}
				event := appevent.NewEvent(appevent.TCPClose, data)
				_ = eb.Broadcast(context.Background(), event) //nolint:errcheck
			},
		},
		ConnectedServersType: primary.ConnectedServersType,
		OnlyServers:          OnlyServers(primary),
		Protocol:             primary.Protocol,
		// Ordered carrier preference (tcp/quic/ws/wt) from the visor config —
		// how this client reaches dmsg servers. Empty = native default.
		Carriers:       primary.Carriers,
		SkipSelfServer: SkipSelfServer(pk, conf),
		// A browser visor rides its host's relay when attached and publishes an
		// entry only while it holds server sessions (browserRelayOnly).
		RelayOnly: browserRelayOnly,
		// The visor runs a dmsg relay acceptor on skyenv.DmsgRelayPort (see
		// initDmsgRelay): streams it carries for attached peers are bounded here.
		MaxRelayedStreams: relayMaxStreams(conf),
	}
	dmsgConf.ClientType = "visor"

	deployments := conf.AllDeployments()
	if len(deployments) == 0 {
		deployments = []Deployment{{}}
	}

	// The plain-HTTP URL is empty in dmsg-only deployments, so use the dmsg:// URL, which httpC
	// carries over this client.
	discURL := deployments[0].Discovery
	if discURL == "" {
		discURL = deployments[0].DiscoveryDmsg
	}
	// The unwrapped live client. Carrier convergence uses it, since the static seeds shadow a
	// server's current AddressWT, CertHashWT and AddressUDP.
	liveHTTPDisc := disc.NewHTTP(discURL, httpC, masterLogger.PackageLogger("dmsgC:disc"))
	primaryC := liveHTTPDisc
	// Try HypervisorDiscovery first, with public discovery as the fallback if the hypervisor is
	// unreachable.
	if deployments[0].HypervisorDiscovery != "" {
		hypC := disc.NewHTTP(deployments[0].HypervisorDiscovery, httpC, masterLogger.PackageLogger("dmsgC:disc:hypervisor"))
		masterLogger.PackageLogger("dmsgC").
			Infof("Using hypervisor dmsg-discovery proxy as primary: %s (public fallback: %s)",
				deployments[0].HypervisorDiscovery, deployments[0].Discovery)
		primaryC = disc.NewFallbackClient(hypC, primaryC, masterLogger.PackageLogger("dmsgC:disc:fallback"))
	}
	if len(primary.LANServers) > 0 {
		masterLogger.PackageLogger("dmsgC").Infof("Using %d LAN DMSG servers (tried first)", len(primary.LANServers))
		primaryC = &lanPriorityDisc{APIClient: primaryC, lanEntries: primary.LANServers}
	}

	// Resolve seeded entries statically, since asking the entry-less dmsg-disc over dmsg
	// hot-loops. Registration still uses this one client.
	if directClient != nil {
		if directOnly {
			primaryC = directClient
		} else {
			primaryC = dmsgclient.NewRegisteringFallbackDiscClient(directClient, primaryC, masterLogger.PackageLogger("dmsgC:disc:fallback"))
		}
	}

	dmsgC := dmsg.NewClient(pk, sk, primaryC, dmsgConf)
	dmsgC.SetLogger(masterLogger.PackageLogger("dmsgC"))
	dmsgC.SetMasterLogger(masterLogger)
	// Give carrier convergence a live lookup that bypasses the static-seed
	// shadow (see liveHTTPDisc above).
	dmsgC.SetLiveDiscovery(liveHTTPDisc)

	// Pre-seed the cache with all configured servers, or server lookups over dmsghttp recurse
	// until the stack overflows.
	seenSeeds := make(map[cipher.PubKey]struct{})
	seedFn := func(srcLabel string, entries []*disc.Entry) {
		for _, srv := range entries {
			if srv == nil || srv.Static.Null() || srv.Server == nil {
				continue
			}
			if _, dup := seenSeeds[srv.Static]; dup {
				continue
			}
			seenSeeds[srv.Static] = struct{}{}
			dmsgC.SeedEntryCache(srv.Static, srv)
			masterLogger.PackageLogger("dmsgC").
				WithField("server_pk", srv.Static.String()).
				WithField("source", srcLabel).
				Debug("Pre-seeded dmsg server entry into cache")
		}
	}
	for i, dep := range deployments {
		seedFn(fmt.Sprintf("deployments[%d].servers", i), dep.Servers)
	}
	seedFn("primary.lan_servers", primary.LANServers)
	// Attach extra deployments so the entry is published to every discovery. init_dmsg can later
	// swap in dmsgfirst clients.
	for i := 1; i < len(deployments); i++ {
		dmsgC.AddDiscovery(
			disc.NewHTTP(cmp.Or(deployments[i].Discovery, deployments[i].DiscoveryDmsg), httpC, masterLogger.PackageLogger("dmsgC:disc")),
			spec.PKFromDmsgURL(deployments[i].DiscoveryDmsg),
		)
	}
	return dmsgC
}

// relayMaxStreams returns dmsg.relay_max_streams or the default. A negative value passes
// through and refuses relaying.
func relayMaxStreams(conf *spec.DmsgConfig) int {
	if conf != nil && conf.RelayMaxStreams != 0 {
		return conf.RelayMaxStreams
	}
	return dmsg.DefaultClientMaxRelayedStreams
}

// SkipSelfServer reports whether the client of a visor with key pk skips its
// own co-resident dmsg server. It does only while it knows another server to connect through.
func SkipSelfServer(pk cipher.PubKey, conf *DmsgConfig) bool {
	return conf.Server != nil && conf.Server.Enabled && !conf.OnlySelfServer(pk)
}

// OnlyServers is the complete server list of a deployment set to servers_only,
// and nil for any other. An empty list stays non-nil, so nothing is dialed.
func OnlyServers(d *spec.Deployment) []*disc.Entry {
	if !d.ServersOnly {
		return nil
	}
	return append([]*disc.Entry{}, d.Servers...)
}
