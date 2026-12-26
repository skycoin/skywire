// Package visor pkg/visor/init.go c3-vis-core
// The table of contents of visor init: it declares and registers the modules. The logic
// is in the init_*.go files.
package visor

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcurl"
	"github.com/skycoin/skywire/pkg/logging"
	vinit "github.com/skycoin/skywire/pkg/visor/visorinit"
)

type visorCtxKey int

const visorKey visorCtxKey = iota

type runtimeErrsCtxKey int

const runtimeErrsKey runtimeErrsCtxKey = iota

const ownerRWX = 0700

// modules is one visor's module graph. To add functionality, add a field here and
// register it in registerModules.
type modules struct {
	// Event broadcasting system
	ebc vinit.Module
	// Address resolver
	ar vinit.Module
	// App discovery
	disc vinit.Module
	// Stun module
	sc vinit.Module
	// SUDPH module
	sudphC vinit.Module
	// STCPR module
	stcprC vinit.Module
	// STCP module
	stcpC vinit.Module
	// QUIC module (#2607 QUIC follow-on)
	quicC vinit.Module
	// WS module: serves the WebSocket transport over the stcpr+WS cmux so
	// browser (wasm) visors can reach this visor over WebSocket
	wsC vinit.Module
	// WT module: serves the WebTransport (QUIC/HTTP3) transport + registers its
	// cert hash with the AR so browser (wasm) visors can dial it
	wtC vinit.Module
	// dmsg pty: a remote terminal to the visor working over dmsg protocol
	ptyModule vinit.Module
	// Dmsg module
	dmsgC vinit.Module
	// Transportability checker ensures the visor can accept transports by creating a self-transport or exiting after 3 failed attempts to create one
	tc vinit.Module
	// TPD concurrency checker removes transports from tpd that the visor does not have registered locally
	tpdco vinit.Module
	// Transport manager
	tr vinit.Module
	// Transport setup
	trs vinit.Module
	// Routing system
	rt vinit.Module
	// Application launcher
	launch vinit.Module
	// CLI
	cli vinit.Module
	// hypervisors to control this visor
	hvs vinit.Module
	// Uptime heartbeat to transport discovery
	uptime vinit.Module
	// Public visors: automatically establish connections to public visors
	pvs vinit.Module
	// Public visor: advertise current visor as public
	pv vinit.Module
	// Transport module (this is not a functional module but a grouping of all heavy transport types initializations)
	tm vinit.Module
	// hypervisor module
	hv vinit.Module
	// Dmsg ctrl module
	dmsgCtrl vinit.Module
	// Dmsg http log server module
	dmsgHTTPLogServer vinit.Module
	// Embedded deployment services on the dmsg HTTP port
	embeddedServices vinit.Module
	ownKeyServices   vinit.Module
	// System survey module
	systemSurvey vinit.Module
	// Dmsg http module
	dmsgHTTP vinit.Module
	// Dmsg trackers module
	dmsgTrackers vinit.Module
	// Skywire Forwarding conn module
	skyFwd vinit.Module
	// Ping module (skywire routes)
	pi vinit.Module
	// Dmsg ping module (dmsg direct connection)
	dmsgPi vinit.Module
	// In-process dmsg server sharing the visor's PK/SK (config-gated, default off)
	dmsgSrv vinit.Module
	// Dmsg server latency tracking (self-ping via each server)
	dmsgServerLatency vinit.Module
	// Embedded Transport Setup Node (separate dmsg client with TPS identity)
	embTPS vinit.Module
	// Embedded Route Setup Node (separate dmsg client with route setup identity)
	embRouteSetup vinit.Module
	// Embedded dmsgweb resolver (localhost SOCKS5 for .dmsg browsing)
	embDmsgWeb vinit.Module
	embWisp    vinit.Module
	hostBridge vinit.Module
	// Clearnet HTTP forward-proxy over dmsg (opt-in, whitelist-gated)
	embFwdProxy vinit.Module
	// Embedded skynetweb resolver (localhost SOCKS5 for .skynet browsing)
	embSkynetWeb vinit.Module
	// Additional resolving proxies from the `resolvers` config list
	embResolvers vinit.Module
	// Native real-origin browse proxy (loopback reverse-proxy origin over dmsg)
	meshProxy vinit.Module
	// Embedded SMTP→skywire bridge (localhost SMTP listener for *.skynet recipients)
	embSkymailBridge vinit.Module
	// UI server module (serves tp-viz)
	// Node health tracking for TPS and RSN
	nodeHealth vinit.Module
	// Auto-register localhost ports for skynet forwarding
	skynetPorts vinit.Module
	// Self-probe: periodic dmsg listener reachability check
	selfProbe vinit.Module
	// Pre-open DmsgAwaitSetupPort listener so it's ready before initRouter
	routerListener vinit.Module
	// Visor-local telemetry store (bbolt + sampler)
	statsMod        vinit.Module
	cxoUserFeedsMod vinit.Module
	// Chat-pair feed manager (opt-in per-partner CXO feeds).
	pairingMod vinit.Module
	// Chat-group feed manager (D1 owner-centric CXO feeds with
	// multi-PK allowlist).
	groupingMod  vinit.Module
	dmsgAsyncMod vinit.Module
	// Skychat 1:1 voice-call manager (dmsg+skynet signaling, RTP media).
	voiceMod vinit.Module
	// coinNodesMod forwards + advertises configured fibercoin nodes
	coinNodesMod vinit.Module
	// regCXOMod publishes this visor's discovery entry as a CXO feed
	// (registration-over-CXO) when opted in
	regCXOMod vinit.Module
	// arBindCXOMod mirrors this visor's AR bindings onto a CXO feed the
	// address-resolver aggregates (AR-bind-over-CXO), always-on/additive
	arBindCXOMod vinit.Module
	// sdRegCXOMod mirrors this visor's live service-discovery entries onto a CXO feed that
	// service-discovery aggregates. It is always on.
	sdRegCXOMod vinit.Module
	// netWatch reacts to a move to another network
	netWatch vinit.Module
	// alertsMod mails when a watched visor goes offline (alerts.go)
	alertsMod vinit.Module
	// ptyFsMountsMod keeps pty_fs_mounts mounted (pty_fs_mounts.go)
	ptyFsMountsMod vinit.Module
	// rawTCPForwardsMod opens the saved remote ports again (raw_tcp_saved.go)
	rawTCPForwardsMod vinit.Module
	// visor that groups all modules together
	vis vinit.Module
}

// registerModules builds the module graph. Dependencies point at fields of the graph, so
// a module may name one assigned later.
func registerModules(logger *logging.MasterLogger) *modules {
	m := &modules{}
	// utility module maker, to avoid passing logger and wrapping each init function
	// in withVisorCtx
	maker := func(name string, f initFn, deps ...*vinit.Module) vinit.Module {
		return vinit.MakeModule(name, withInitCtx(f), logger, deps...)
	}
	m.dmsgHTTP = maker("dmsg_http", initDmsgHTTP)
	m.ebc = maker("event_broadcaster", initEventBroadcaster)
	m.ar = maker("address_resolver", initAddressResolver, &m.dmsgC, &m.sc, &m.dmsgHTTP)
	m.disc = maker("discovery", initDiscovery, &m.dmsgC, &m.sc, &m.dmsgHTTP)
	m.tr = maker("transport", initTransport, &m.ar, &m.ebc, &m.dmsgHTTP)

	m.sc = maker("stun_client", initStunClient)
	// Watches for a move to another network and refreshes what the visor
	// advertises (netmove.go).
	m.netWatch = maker("network_watch", initNetworkWatch, &m.ar, &m.tr, &m.dmsgC)
	m.sudphC = maker("sudph", initSudphClient, &m.sc, &m.tr)
	m.stcprC = maker("stcpr", initStcprClient, &m.tr)
	m.stcpC = maker("stcp", initStcpClient, &m.tr)
	m.quicC = maker("quic", initQuicClient, &m.tr)
	m.wsC = maker("swsr", initWSClient, &m.tr)
	m.wtC = maker("swtr", initWTClient, &m.tr)
	m.dmsgC = maker("dmsg", initDmsg, &m.ebc, &m.dmsgHTTP)
	m.dmsgCtrl = maker("dmsg_ctrl", initDmsgCtrl, &m.dmsgC, &m.tr)
	// This mounts /pty on top of dmsgpty, so it must run after pty setup.
	m.dmsgHTTPLogServer = maker("dmsghttp_logserver", initDmsgHTTPLogServer, &m.dmsgC, &m.tr, &m.ptyModule)
	m.systemSurvey = maker("system_survey", initSystemSurvey, &m.dmsgHTTPLogServer)
	// Embedded services need the logserver mux. Own-key services start first with no deps,
	// since the AR client blocks until an AR answers, and one of them may be it.
	m.ownKeyServices = maker("own_key_services", initOwnKeyServices)
	m.embeddedServices = maker("embedded_services", initEmbeddedServices, &m.dmsgC, &m.dmsgHTTPLogServer,
		&m.statsMod, &m.regCXOMod, &m.arBindCXOMod, &m.sdRegCXOMod)
	m.dmsgTrackers = maker("dmsg_trackers", initDmsgTrackers, &m.dmsgC)

	m.ptyModule = maker("dmsg_pty", initDmsgpty, &m.dmsgC)
	m.embRouteSetup = maker("embedded_route_setup", initEmbeddedRouteSetup, &m.dmsgC)
	m.embDmsgWeb = maker("embedded_dmsgweb", initEmbeddedDmsgWeb, &m.dmsgC)
	m.embFwdProxy = maker("dmsg_forward_proxy", initDmsgForwardProxy, &m.dmsgC)
	m.embSkymailBridge = maker("embedded_skymail_bridge", initEmbeddedSkymailBridge, &m.dmsgC)
	// The embedded Wisp server dials egress per stream. It depends on launch only so
	// skysocks-client can bind first.
	m.embWisp = maker("embedded_wisp", initEmbeddedWisp, &m.launch)
	m.hostBridge = maker("host_bridge", initHostBridge, &m.launch)
	// Open DmsgAwaitSetupPort as soon as dmsgC is ready, so peers dialing during rt init find
	// a listener.
	m.routerListener = maker("router_listener", initRouterListener, &m.dmsgC)
	m.rt = maker("router", initRouter, &m.tr, &m.dmsgC, &m.dmsgHTTP, &m.embRouteSetup, &m.routerListener)
	// skynetweb depends on the router being up, unlike dmsgweb.
	m.embSkynetWeb = maker("embedded_skynetweb", initEmbeddedSkynetWeb, &m.rt)
	// resolvers may hold both kinds, so depend on rt. Gating on the configured kinds would
	// make the graph depend on config.
	m.embResolvers = maker("embedded_resolvers", initEmbeddedResolvers, &m.rt)
	// The mesh browse proxy needs rt, which brings up dmsgC and sets v.router for the skynet
	// transport.
	m.meshProxy = maker("mesh_proxy", initMeshProxy, &m.rt)
	// launch must wait on the embedded resolving proxies, or their app rows and autostart
	// race their inits.
	m.launch = maker("launcher", initLauncher, &m.ebc, &m.disc, &m.dmsgC, &m.tr, &m.rt, &m.embDmsgWeb, &m.embSkynetWeb, &m.embResolvers)
	// cli depends on tr so v.tpM is set, or the transport-RPC mux is skipped and every
	// TransportRPCCall fails.
	m.cli = maker("cli", initCLI, &m.tr)
	// hvs depends on tr, or ServeRPCClient always falls back to dmsg.
	m.hvs = maker("hypervisors", initHypervisors, &m.dmsgC, &m.tr)
	m.uptime = maker("uptime", initUptimeHeartbeat, &m.dmsgHTTP)
	m.pv = maker("public_autoconnect", initPublicAutoconnect, &m.tr, &m.disc)
	m.trs = maker("transport_setup", initTransportSetup, &m.dmsgC, &m.tr)
	m.tm = vinit.MakeModule("transports", vinit.DoNothing, logger, &m.sc, &m.sudphC, &m.dmsgCtrl, &m.dmsgHTTPLogServer, &m.dmsgTrackers, &m.launch)
	m.pvs = maker("public_visor", initPublicVisor, &m.tr, &m.ar, &m.disc, &m.stcprC)
	m.skyFwd = maker("sky_forward_conn", initSkywireForwardConn, &m.dmsgC, &m.dmsgCtrl, &m.tr, &m.launch)
	m.pi = maker("ping", initPing, &m.dmsgC, &m.tm)
	m.dmsgPi = maker("dmsg_ping", initDmsgPing, &m.dmsgC)
	// &m.tr: the in-process server serves on the transport stage's shared TCP
	// cmux branch by default, so that stage must have bound it first.
	m.dmsgSrv = maker("dmsg_server", initDmsgServer, &m.dmsgC, &m.tr)
	m.dmsgServerLatency = maker("dmsg_server_latency", initDmsgServerLatency, &m.dmsgPi)
	m.tc = maker("transportable", initEnsureVisorIsTransportable, &m.dmsgC, &m.tm, &m.stcprC)
	m.tpdco = maker("tpd_concurrency", initEnsureTPDConcurrency, &m.dmsgC, &m.tm)
	m.embTPS = maker("embedded_tps", initEmbeddedTPS, &m.dmsgC)
	m.nodeHealth = maker("node_health", initNodeHealth, &m.dmsgC)
	m.selfProbe = maker("self_probe", initSelfProbe, &m.dmsgC, &m.dmsgHTTPLogServer, &m.rt)
	// Register skynet forward ports after cli, ui and logserver are listening.
	m.skynetPorts = maker("skynet_ports", initSkynetForwardPorts, &m.cli, &m.dmsgHTTPLogServer, &m.skyFwd)
	// Stats probes are pull-style and tolerate nil, so a subsystem still starting just reads
	// offline.
	m.statsMod = maker("stats", initStats, &m.tr, &m.dmsgC, &m.launch)
	// User-feed registry depends on stats (it shares the logserver
	// hookup) and dmsgC (each user feed gets its own dmsg listener).
	m.cxoUserFeedsMod = maker("cxo_user_feeds", initCXOUserFeeds, &m.statsMod, &m.dmsgC)
	// Chat-pair manager: opt-in per-partner CXO feeds with allowlist.
	// Depends only on dmsgC.
	m.pairingMod = maker("pairing", initPairing, &m.dmsgC)
	// Owner-centric chat group CXO feeds, with their own bbolt store. See init_group.go.
	m.groupingMod = maker("grouping", initGrouping, &m.dmsgC)
	// dmsg-async: inbox host and this visor's own inbox. See dmsg_async.go.
	m.dmsgAsyncMod = maker("dmsg_async", initDmsgAsync, &m.dmsgC)
	// Skychat 1:1 voice: signaling + RTP media over dmsg/skynet. Depends on
	// dmsgC. See init_voice.go.
	m.voiceMod = maker("voice", initVoice, &m.dmsgC)
	// Forwards coin-node APIs over dmsg and registers type=coin in SD while healthy.
	// See init_coinnode.go.
	m.coinNodesMod = maker("coin_nodes", initCoinNodes, &m.dmsgC, &m.skyFwd)
	// Mirrors the signed discovery entry onto a CXO feed for dmsg-discovery whenever its PK
	// resolves. There is no opt-in flag. See init_registration_cxo.go.
	m.regCXOMod = maker("registration_cxo", initRegistrationCXO, &m.dmsgC, &m.statsMod)
	// Mirrors AR bindings onto a CXO feed the AR aggregates, saving re-registration
	// handshakes. See init_ar_bind_cxo.go.
	m.arBindCXOMod = maker("ar_bind_cxo", initARBindCXO, &m.ar, &m.dmsgC, &m.statsMod)
	// Mirrors the live SD entries onto a CXO feed, saving the 90s HTTP re-POST.
	// See init_sd_reg_cxo.go.
	m.sdRegCXOMod = maker("sd_reg_cxo", initSDRegCXO, &m.disc, &m.dmsgC, &m.statsMod)
	m.alertsMod = maker("alerts", initAlerts, &m.dmsgC)
	m.ptyFsMountsMod = maker("pty_fs_mounts", initPtyFsMounts, &m.dmsgC)
	m.rawTCPForwardsMod = maker("raw_tcp_forwards", initRawTCPForwards, &m.dmsgC)
	m.vis = vinit.MakeModule("visor", vinit.DoNothing, logger, &m.ebc, &m.ar, &m.disc, &m.ptyModule,
		&m.tr, &m.rt, &m.launch, &m.cli, &m.hvs, &m.uptime, &m.pv, &m.pvs, &m.trs, &m.stcpC, &m.stcprC, &m.quicC, &m.wsC, &m.wtC, &m.skyFwd, &m.pi, &m.dmsgPi, &m.dmsgSrv, &m.dmsgServerLatency, &m.systemSurvey, &m.tc, &m.tpdco, &m.embTPS, &m.embRouteSetup, &m.embDmsgWeb, &m.embFwdProxy, &m.embSkynetWeb, &m.embResolvers, &m.meshProxy, &m.embSkymailBridge, &m.embWisp, &m.hostBridge, &m.nodeHealth, &m.selfProbe, &m.skynetPorts, &m.statsMod, &m.cxoUserFeedsMod, &m.pairingMod, &m.groupingMod, &m.dmsgAsyncMod, &m.voiceMod, &m.coinNodesMod, &m.regCXOMod, &m.arBindCXOMod, &m.sdRegCXOMod, &m.embeddedServices, &m.ownKeyServices, &m.netWatch, &m.alertsMod, &m.ptyFsMountsMod, &m.rawTCPForwardsMod)

	// Hypervisor includes the full visor module tree so all services
	// (CLI, transports, pings, public visor, etc.) run in hypervisor mode.
	m.hv = maker("hypervisor", initHypervisor, &m.vis)
	return m
}

type initFn func(context.Context, *Visor, *logging.Logger) error

// ErrNoVisorInCtx is returned when visor is not set in module initialization context
var ErrNoVisorInCtx = errors.New("visor not set in module initialization context")

// ErrNoErrorsCtx is returned when errors channel is not set in module initialization context
var ErrNoErrorsCtx = errors.New("errors not set in module initialization context")

// withInitCtx wraps an init function as a module hook. The context must carry the visor
// under visorKey and the runtime errors channel.
func withInitCtx(f initFn) vinit.Hook {
	return func(ctx context.Context, log *logging.Logger) (err error) {
		val := ctx.Value(visorKey)
		v, ok := val.(*Visor)
		if !ok && v == nil {
			return ErrNoVisorInCtx
		}
		val = ctx.Value(runtimeErrsKey)
		errs, ok := val.(chan error)
		if !ok && errs == nil {
			return ErrNoErrorsCtx
		}
		// Recover a panicking module init, which would otherwise kill the process. Resume re-runs
		// the graph and can hit non-idempotent inits.
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("module init panicked: %v", r)
				logging.LogRecovered(log, "module init", r)
			}
		}()
		return f(ctx, v, log)
	}
}

func getErrors(ctx context.Context) chan error {
	val := ctx.Value(runtimeErrsKey)
	errs, ok := val.(chan error)
	if !ok && errs == nil {
		// ok to panic because with check for this value in withInitCtx
		// probably will never be reached, but better than generic NPE just in case
		panic("runtime errors channel is not set in context")
	}
	return errs
}

func getHTTPClient(ctx context.Context, v *Visor, service string) (*http.Client, error) {

	var serviceURL dmsgcurl.URL
	var delegatedServers []cipher.PubKey
	err := serviceURL.Fill(service)

	if serviceURL.Scheme == "dmsg" {
		if err != nil {
			return nil, fmt.Errorf("provided URL is invalid: %w", err)
		}
		// v.dClient is normally set, but an empty-keyring build may leave it nil, so fail clearly
		// instead of crashing.
		if v.dClient == nil {
			return nil, fmt.Errorf("dmsg direct client unavailable (no configured/cached/embedded dmsg servers); cannot resolve %s", serviceURL.Host)
		}
		// get delegated servers and add them to the client entry
		servers, err := v.dClient.AvailableServers(ctx)
		if err != nil {
			return nil, fmt.Errorf("error getting AvailableServers: %w", err)
		}
		// randomize dmsg servers list for load distribution (not security-
		// sensitive — a weak RNG is fine and crypto/rand would be needless).
		rand.Shuffle(len(servers), func(i, j int) { //nolint:gosec // non-crypto shuffle for dmsg-server load distribution
			servers[i], servers[j] = servers[j], servers[i]
		})
		for _, server := range servers {
			delegatedServers = append(delegatedServers, server.Static)
		}

		clientEntry := &dmsgdisc.Entry{
			Client: &dmsgdisc.Client{
				DelegatedServers: delegatedServers,
			},
			Static: serviceURL.Addr.PK,
		}
		// A service on a key that also runs a dmsg server, such as the visor's
		// own, must not drop that server from the direct client.
		if prev, perr := v.dClient.Entry(ctx, serviceURL.Addr.PK); perr == nil && prev.Server != nil {
			clientEntry.Server = prev.Server
		}

		err = v.dClient.PostEntry(ctx, clientEntry)
		if err != nil {
			return nil, fmt.Errorf("error saving clientEntry: %w", err)
		}
		// initDmsgHTTP connects asynchronously and closes the channel once v.dmsgHTTP is set.
		select {
		case <-v.dmsgHTTPReady:
		case <-ctx.Done():
			return nil, fmt.Errorf("DMSG HTTP transport not ready: %w", ctx.Err())
		}
		if v.dmsgHTTP == nil {
			return nil, fmt.Errorf("DMSG HTTP transport failed to initialize")
		}
		return v.dmsgHTTP, nil
	}
	// Deployment services are dmsg-only, so fail loudly on a clearnet URL.
	return nil, fmt.Errorf("deployment service %q is not a dmsg:// URL — plain HTTP to deployment services is no longer supported", service)
}
