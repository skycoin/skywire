// Package visor pkg/visor/visor.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/toqueteos/webbrowser"
	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/app/appdisc"
	"github.com/skycoin/skywire/pkg/app/appevent"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	dmsgcmdutil "github.com/skycoin/skywire/pkg/dmsg/cmdutil"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/flightrec"
	"github.com/skycoin/skywire/pkg/gcmon"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/serviceuptime"
	skycall "github.com/skycoin/skywire/pkg/skychat/call"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/transport/network/stcp"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/accesslog"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/logstore"
	"github.com/skycoin/skywire/pkg/visor/stats"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/visor/visorinit"
)

var (
	// ErrVisorNotAvailable represents error for unavailable visor
	ErrVisorNotAvailable = errors.New("no visor available")
	// ErrAppProcNotRunning represents lookup error for App related calls.
	ErrAppProcNotRunning = errors.New("no process of given app is running")
	// ErrProcNotAvailable represents error for unavailable process manager
	ErrProcNotAvailable = errors.New("no process manager available")
	// ErrTrpMangerNotAvailable represents error for unavailable transport manager
	ErrTrpMangerNotAvailable = errors.New("no transport manager available")
	// ErrAppLauncherNotAvailable represents error for unavailable app launcher
	ErrAppLauncherNotAvailable = errors.New("no app launcher available")
	// ErrRouterNotReady represents error for router not yet initialized
	ErrRouterNotReady = errors.New("router not ready")
)

const (
	shortHashLen = 6
	// moduleShutdownTimeout is the timeout given to a module to shutdown cleanly.
	// Otherwise the shutdown logic will continue and report a timeout error.
	moduleShutdownTimeout = time.Second * 4

	// shutdownLimit ends a shutdown that a stuck part would hold up for good.
	shutdownLimit        = 2 * time.Minute
	runtimeLogMaxEntries = 300
)

// Limits of the HTTP servers the visor runs, over dmsg and locally.
const (
	httpReadTimeout       = 30 * time.Second
	httpWriteTimeout      = 60 * time.Second
	httpIdleTimeout       = 90 * time.Second
	httpReadHeaderTimeout = 10 * time.Second
)

var mLog = initLogger()

// Visor provides messaging runtime for Apps by setting up all
// necessary connections and performing messaging gateway functions.
type Visor struct {
	closeStack []closer

	// hostBridge is the session to a host bridge. See hostbridge.go.
	hostBridge hostBridgeState

	// scpTransfers holds the running VisorSCP transfers.
	scpTransfers scpTransfers

	// tempLog is the log level set for a while from /debug/loglevel.
	tempLog tempLogLevel

	// svcFetch caches FetchServiceData's service-discovery lists, one fetch in flight per key.
	// See svcFetchCached.
	svcFetch svcFetchCache

	// Suspend tears down networking but keeps the local CLI RPC so Resume can rebuild it.
	// Suspend cancels networkCtx, and cliLocalUp keeps the local listener set up once.
	suspendMu     sync.Mutex
	suspended     bool
	cliLocalUp    bool
	networkCtx    context.Context
	networkCancel context.CancelFunc

	ctx  context.Context // stored so RPC handlers can derive child contexts
	conf *visorconfig.V1
	opts Options
	// ptyFsMounts are the running pty_fs_mounts (pty_fs_mounts.go).
	ptyFsMounts ptyFsMounts
	// modelKeyUpstream replaces modelKeyUpstreamDefault when set, in tests.
	modelKeyUpstream string
	log              *logging.Logger
	logstore         logstore.Store
	logBcast         *logging.Broadcaster // fans entries out to gRPC StreamAppLogs subscribers

	// skyenvSeen is each mirrored setting as skywire.conf last saw it.
	skyenvMu   sync.Mutex
	skyenvSeen map[string][2]string

	startedAt       time.Time
	startupComplete chan struct{}

	ebc   *appevent.Broadcaster // event broadcaster
	dmsgC *dmsg.Client
	// dmsgHTTPTr is DmsgHTTP's shared keep-alive transport (dmsg_over_skynet.go).
	dmsgHTTPOnce sync.Once
	dmsgHTTPTr   *http.Transport

	// wasmModuleRef refreshes the js/wasm module this visor serves for the
	// desk (wasmmodule.go); nil when it does not.
	wasmModuleOnce sync.Once
	wasmModuleRef  *wasmModuleRefresher

	// dmsgSkynet counts how dials to .dmsg peers went (dmsg_over_skynet.go).
	dmsgSkynet dmsgSkynetStats
	// reach holds this visor's reach card and the peers' it fetched (reach_card.go).
	reach reachCards
	// tpList caches the signed list GET /transports serves.
	tpList      transportListCache
	dmsgDC      *dmsg.Client       // dmsg direct client
	dClient     dmsgdisc.APIClient // dmsg direct api client
	dmsgHTTP    *http.Client       // dmsghttp client
	dmsgHTTPMux *http.ServeMux     // what the dmsg HTTP port serves: the log server at /, embedded services under their prefixes

	// embedded holds config.embedded_services, built once; cxoPubs are the
	// visor's CXO publishers by port, lent to them.
	embedded           embeddedSet
	cxoPubsMu          sync.Mutex
	cxoPubs            map[uint16]*treestore.Publisher
	dmsgHTTPReady      chan struct{}  // closed when dmsgHTTP is set
	awaitSetupListener *dmsg.Listener // pre-opened DmsgAwaitSetupPort listener; consumed by initRouter

	// dmsgWL is the live whitelist shared with pty.Host and dmsgscp.Host, so VisorCat honors
	// runtime changes. It is the scp list if set, else dmsgpty's, nil without Dmsgpty config.
	dmsgWL pty.Whitelist

	// dmsgPty is the live pty.Host, for remote pty operations from the RPC layer. It is nil when
	// initDmsgpty was skipped.
	dmsgPty *pty.Host

	// DMSG tracker state
	dmsgTracker dtmState

	// STUN client state
	stun stunState
	// netMove tracks the network the visor is on and reacts to a move (netmove.go).
	netMove netMoveState
	// meter is the metered signal and the mode it puts the visor in.
	meter meterState

	tpM *transport.Manager
	// dmsgSharedLis is the transport port's cmux branch for the in-process dmsg server. It is
	// nil when the server is off, separately keyed or pinned to its own address.
	dmsgSharedLis net.Listener
	// dmsgFactory lets the co-resident dmsg server register its WebSocket and QUIC handlers on
	// the shared port. It is set only when the port is shared.
	dmsgFactory interface {
		SetDmsgWSHandler(any)
		SetDmsgQUICServer(any) (net.Addr, error)
		SetDmsgWTServer(srv any, advertise func(addr net.Addr, certHash, nextCertHash [32]byte)) (bool, error)
	}
	// dmsgSrvRole records the in-process dmsg server that actually started (nil if none), so
	// `visor state --select roles` reports the running one.
	dmsgSrvRole atomic.Pointer[visorapi.DmsgServerRole]

	// dmsgSelfOnly is set when the visor's own-key dmsg server is the only one it
	// knows, so its client connects to that server and nothing waits for the client first.
	dmsgSelfOnly bool

	// dmsgSrv is the running own-key in-process dmsg server, for reporting its clients.
	// config_path mode stores nothing here.
	dmsgSrv atomic.Pointer[dmsg.Server]

	// pinnedProxyExit is the skysocks-client --srv key in the config at boot, nil if none, so
	// `proxy status` can show it when the app runs on a different exit.
	pinnedProxyExit atomic.Pointer[string]

	// pinnedProxyExitError says why the pinned exit is not relaying, "" while it
	// relays. Kept by holdPinnedProxyExit.
	pinnedProxyExitError atomic.Pointer[string]

	// proxyAutoExit is the exit the auto-exit loop runs skysocks-client on.
	// Memory only: the visor's own choice is never persisted.
	proxyAutoExit atomic.Pointer[string]

	// localGraph is an extra transport-graph source merged into every
	// GetAllTransports answer (see local_graph.go).
	localGraphMu sync.RWMutex
	localGraph   LocalGraphSource
	arClient     addrresolver.APIClient
	router       router.Router
	rfClient     rfclient.Client

	// homeVisors caches the visor list home.skynet shows.
	homeVisors homeVisorCache

	// caddySites caches the site names a local Caddy reports.
	caddySites siteCache

	// contacts is the address book, opened on first use.
	contacts contactBook
	// contactNames is the book as resolver names, reused for a few seconds.
	contactNames contactNameCache

	// async is dmsg-async: the inbox host and this visor's own inbox.
	async asyncState

	// visorCharts samples this visor's load and traffic for /status/visor.
	visorCharts atomic.Pointer[visorCharts]

	procM       appserver.ProcManager // proc manager
	appL        *launcher.AppLauncher // app launcher
	serviceDisc appdisc.Factory
	initLock    *sync.RWMutex
	closeMu     *sync.RWMutex
	// runtimeErrors receives failed modules' errors, so init and shutdown can show any left
	// over from concurrent parts of modules.
	runtimeErrors chan error

	// Aggregate health flag set by all subsystems, where any unhealthy one means connecting.
	// The /visors/{pk}/health API response needs it.
	isServicesHealthy *internalHealthInfo
	// Per-subsystem health flags so the UI can show which subsystem is
	// actually unhealthy instead of one generic "services" label.
	isUptimeTrackerHealthy    *internalHealthInfo
	isAutoconnectHealthy      *internalHealthInfo
	isTransportabilityHealthy *internalHealthInfo
	remoteVisors              map[cipher.PubKey]Conn // remote hypervisors the visor is attempting to connect to
	connectedHypervisors      map[cipher.PubKey]bool // remote hypervisors the visor is currently connected to
	// peerWhitelist is the live "who may manage this visor" set for every management surface,
	// seeded from config and extended at runtime by hypervisors. See peer_whitelist.go.
	peerWhitelist pty.Whitelist
	// vouchedKeys are the keys each connected hypervisor vouched for.
	vouchedKeys   map[cipher.PubKey][]cipher.PubKey
	vouchedKeysMu sync.Mutex
	// peerSessions ends what a peer has open when its key is removed or limited.
	peerSessions pty.PeerSessions
	// ptyWhitelist is who may open a shell or use files here: peerWhitelist,
	// or pty.whitelist alone on a phone. See newPtyWhitelist.
	ptyWhitelist pty.Whitelist
	// requestLog keeps the resolving proxies' recent requests for the status pages.
	requestLog *proxystatus.RequestLog

	// hvPair is the hypervisor pairing state (pairing_hv.go), made on first use.
	hvPairOnce sync.Once
	hvPair     *hvPairing
	// hypervisorCancels holds the cancel funcs of runtime-added hypervisors (AddHypervisor),
	// used by RemoveHypervisor. Config-loaded ones are not in it.
	hypervisorCancels map[cipher.PubKey]context.CancelFunc
	// hvLinks carries the goodbye owed to each hypervisor.
	hvLinksMu sync.Mutex
	hvLinks   map[cipher.PubKey]*hvLink

	// Allowed ports for app connections (legacy — being replaced by forwardedPorts)
	allowed allowedPortsState

	// Rich port forwarding with metadata, whitelist, landing page integration
	forwardedPorts *ForwardedPorts
	// rawTCPForwards is the saved remote ports mapped to local ones.
	rawTCPForwards *rawTCPForwardsSaved
	forwardPeers   forwardPeers
	forwardConns   forwardConns
	// forwardAccess writes who visits the forwarded ports and sites.
	forwardAccess *accesslog.Log

	// Persisted dmsg server entries, so the bootstrap client uses the last learned addresses
	// rather than possibly stale ones in skywire.json.
	dmsgServersCache *DmsgServersCache

	// deploySvcMu serializes applying the deployment services config, which both the CXO feed
	// and the hourly dmsg-HTTP refresh can deliver.
	deploySvcMu sync.Mutex
	// deploySvcLast is the last applied services config, also in memory so hosts that cannot
	// write files tell deployment from operator values. Guarded by deploySvcMu.
	deploySvcLast *visorconfig.Services

	// DMSG listeners for forwarded ports (dmsg=true). Each entry is a
	// function that closes the port's listeners.
	dmsgFwdMu        sync.Mutex
	dmsgFwdListeners map[int]context.CancelFunc

	// udpClientBridges holds active client-side UDP forwards (#2607) by local port. Started by
	// DialUDPForward and stopped by StopUDPForward.
	udpFwdMu         sync.Mutex
	udpClientBridges map[int]*UDPBridge

	// Service handler registry — maps ports to connection handlers
	// so the sky-forwarding server can dispatch without localhost TCP.
	services *ServiceRegistry

	// Visor-global notification hub — apps publish user-facing
	// notifications here and it picks the sink that can reach the user.
	notifyHub *NotifyHub

	// Skywire ping state
	ping pingState

	// DMSG ping state
	dmsgPing dmsgPingState

	// Survey state
	survey surveyState

	// Cached geolocation data from geoIP service
	geo geoState

	// UI server state (dynamically started/stopped via RPC)
	ui uiState

	// Embedded Transport Setup Node (nil if tps_sk not configured)
	embeddedTPS *embeddedTPS

	// Embedded Route Setup Node (nil if route_setup_sk not configured)
	embeddedRouteSetup *EmbeddedRouteSetup

	// arSelf caches our AR bind state per transport type, so ARSelfInfo does not query AR.
	arSelf arSelfState

	// Visor-local telemetry tracker (nil if Stats.Disabled), owning <local_path>/stats.db. The
	// /stats/* handlers and CXO publisher read it.
	statsTracker *stats.Tracker

	// Uptime recorder of the visor itself, with version history (nil when not wired). It owns
	// <local_path>/uptime.db and serves /uptime/*.
	uptimeRecorder *serviceuptime.Recorder

	// User-registered CXO TreeStore feeds by name, each with its own dmsg port. The system feed
	// is published separately (systemCXOFeed).
	cxoUserFeeds   map[string]*cxoUserFeed
	cxoUserFeedsMu sync.Mutex

	// systemCXOPub is the telemetry/tp-list feed publisher, kept for CXOFeedStates. It is nil
	// until initStats or with Stats.Disabled. Guarded by cxoUserFeedsMu.
	systemCXOPub *treestore.Publisher

	// tpdLeafPubReason is why the CXO tp-list publisher was never handed to the transport
	// manager, empty if wired. Shown by `visor state --select cxo`. Guarded by cxoUserFeedsMu.
	tpdLeafPubReason string

	// tplistCXOPub is the dedicated tp-list feed publisher, nil if initStats fell back to the
	// telemetry feed. Guarded by cxoUserFeedsMu.
	tplistCXOPub *treestore.Publisher

	// regCXOPub publishes this visor's discovery entry over CXO, kept so `visor state` shows
	// denied subscribers, which are otherwise invisible. Guarded by cxoUserFeedsMu.
	regCXOPub *treestore.Publisher

	// sdRegCXOPub publishes SD registrations over CXO, kept so `visor state` shows denied
	// subscribers, which are otherwise invisible. Guarded by cxoUserFeedsMu.
	sdRegCXOPub *treestore.Publisher

	// systemFeedServices are the services whose registrations ride the system
	// feed (system_feed_registrations.go). Guarded by cxoUserFeedsMu.
	systemFeedServices []string
	// sysFeedAnnounceOK is when the system feed last reached TPD, in Unix ns.
	sysFeedAnnounceOK atomic.Int64

	// sdEntryMirror mirrors the live SD entries onto the SD-registration CXO feed. It is never
	// nil and every servicedisc client gets it, feed or not. See init_sd_reg_cxo.go.
	sdEntryMirror *sdEntryMirror

	// gatedCXOFeeds are service-consumed publishers with the consumer PK, so allowlists are
	// re-applied when the peer whitelist changes. Guarded by gatedCXOFeedsMu.
	gatedCXOFeeds   []gatedCXOFeed
	gatedCXOFeedsMu sync.Mutex

	// pairing holds the chat-pair feed manager, store and inbox, set by init_pairing.go. It is
	// nil when disabled, and RPC handlers then return ErrPairingDisabled.
	pairing pairingState

	// grouping holds the chat-group feed manager, store and inbox, set by init_group.go. It is
	// nil when group chat is disabled.
	grouping groupState

	// voice is the skychat 1:1 voice-call manager, brought up by init_voice.go. It is nil when
	// dmsg is unavailable.
	voice *skycall.Manager

	// voiceAudio is the host app's mic and speaker over the local API, used when the visor has
	// no audio device (the Android default). See init_voice.go.
	voiceAudio *skycall.Bridge

	// groupStreamSendCounter counts successful StreamGroupMessages sends across both PingServers
	// (GroupInfo.StreamSendCount), to localize drops between inbox and CLI.
	groupStreamSendCounter atomic.Uint64

	// Embedded DMSG Web resolver (nil if dmsg_web.enable is false).
	// Provides a localhost SOCKS5 proxy that resolves .dmsg hosts.
	embeddedDmsgWeb *EmbeddedDmsgWeb

	// Embedded Skynet Web resolver (nil if skynet_web.enable is false).
	// Like embeddedDmsgWeb but for .skynet hosts, dialed via the visor's router.
	embeddedSkynetWeb *EmbeddedSkynetWeb
	// Extra resolving proxies from the `resolvers` config list, beyond dmsg_web and skynet_web.
	// Empty by default. See embedded_resolvers.go.
	embeddedResolvers []*embeddedResolver
	// Embedded SMTP to skywire bridge for a co-located Postfix, nil unless skymail_bridge.enable
	// is set. Standalone hosts use cmd/smb.
	embeddedSkymailBridge *EmbeddedSkymailBridge
	tpdAnnounce           tpdAnnounceStats           // announces of the transport-list feed, for visor state
	tpdFeed               atomic.Pointer[tpdFeedRef] // the transport-list feed, for tpdFeedHealthy
	arBindings            arBindingsIndex            // the address resolver's bindings feed, for lookups
	autoTpCooldown        autoTpCooldown             // automatic transports that failed recently, by peer and type
	// mailHandler, when set, stands in for the skymail app's control surface.
	mailHandler  http.Handler
	embeddedWisp *EmbeddedWisp
	// Shared VStreamMux for skynet forwarding (route ID 0).
	// Used by both the forwarding server (Accept) and the skynetweb dialer (Dial).
	skynetFwdMux *transport.VStreamMux
	// hostedKeys maps keys of own-key services in this visor (cipher.PubKey) to the signature
	// naming this visor as host (cipher.Sig). handleServerConn hands them streams.
	hostedKeys sync.Map
	// svcHosts caches the host visor of each deployment service it dials.
	svcHosts serviceHosts
	// feedRedials spaces the moves of feed conns off dmsg (cxoRedial).
	feedRedials  feedRedials
	appDirectMux *transport.VStreamMux // direct skywire-network app dials (route ID 0); diag only
	// Visor RPC mux over transport, shared by server and dialer. The transport.Manager routes
	// VisorRPCPacket to one handler, so a separate dial mux would hang.
	transportRPCMux *transport.VStreamMux
	// fastTransports are the direct transports being made for waiting dials.
	fastTransports fastTransportRaces
	// fastTransportUpgrades are the stcpr or squicr dials to peers that have only sudph or WebRTC.
	fastTransportUpgrades fastTransportUpgrades

	// Hypervisor instance (nil if never initialized; may be enabled/disabled at runtime)
	hvInstance *Hypervisor
	// rpcTunnels holds the RPC tunnels this visor answers for, see rpc_tunnel.go.
	rpcTunnels rpcTunnelTable
	// alertSvc is the offline alerts (alerts.go), set by initAlerts.
	alertsMu sync.RWMutex
	alertSvc *alerts.Service
	// pressure is the visor's resource pressure, see pressure.go.
	pressure pressureState

	// Public autoconnect runtime control
	autoconnect autoconnectState

	// Public visor registration with validation
	publicVisor publicVisorState

	// DMSG server latency tracking (for preferring low-latency servers)
	dmsgLatency dmsgLatencyState

	// Setup node health tracking (TPS and RSN)
	nodeHealthTracker *NodeHealthTracker

	// Log server references for health stats
	logServer logServerState

	// STCP PK table for runtime address injection (tp add -t stcp --addr)
	stcpTable stcp.PKTable

	// cxoSubMgr manages on-demand CXO subscriptions for the visualizer and metrics tabs, which
	// call AcquireFor and ReleaseFor. It is nil without the hypervisor.
	cxoSubMgr *CXOSubscriptionManager
	// routingPinOnce pins FeedTPDRouting on the first route calculation
	// (see cxoAwareTPD.getAllTransportsBase).
	routingPinOnce sync.Once
}

// pingState is a ping connection, keyed by PingRouteRef (PK and RouteIndex) so parallel
// routes to one peer coexist. PingRoutePrimary(pk) is RouteIndex 0.
type pingState struct {
	conns    map[PingRouteRef]ping
	mu       *sync.Mutex
	pcktSize int
}

// geoState caches geolocation and the public IP seen by a dmsg server, which works without
// UDP, unlike STUN. The Overview prefers that IP.
type geoState struct {
	data     *GeoData
	publicIP string
	mu       sync.RWMutex
}

// uiState manages the dynamically started/stopped UI server.
type uiState struct {
	mu      sync.Mutex
	server  *http.Server
	addr    string
	running bool
}

// autoconnectState manages public autoconnect runtime control.
type autoconnectState struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	running bool
}

// publicVisorState manages public visor registration.
type publicVisorState struct {
	updater *appdisc.PublicVisorUpdater
	mu      sync.Mutex
	// ready is set once the discovery and stcpr are up. applyMu orders the changes.
	ready   atomic.Bool
	applyMu sync.Mutex
}

// dtmState manages the DMSG tracker manager lifecycle.
type dtmState struct {
	manager   *dmsgtracker.Manager
	ready     chan struct{}
	readyOnce sync.Once
}

// stunState manages STUN client state.
type stunState struct {
	// client is replaced whole when a network move re-probes STUN.
	client    atomic.Pointer[network.StunDetails]
	ready     chan struct{}
	readyOnce sync.Once
}

// dmsgPingState manages DMSG ping connections.
type dmsgPingState struct {
	conns map[cipher.PubKey]ping
	mu    *sync.Mutex
}

// dmsgLatencyState tracks DMSG server latencies.
type dmsgLatencyState struct {
	servers map[cipher.PubKey]time.Duration
	mu      sync.RWMutex
}

// allowedPortsState manages ports allowed for app connections.
type allowedPortsState struct {
	ports map[int]bool
	mu    *sync.RWMutex
}

// surveyState manages system survey data.
type surveyState struct {
	data visorconfig.Survey
	mu   *sync.RWMutex
	// Outcome of the last survey push to the reward system (reward_push.go), shown in Summary
	// because a rejected push differs from no reward address. Guarded by mu.
	pushAttempted bool
	pushEligible  bool
	pushReason    string
	pushAt        time.Time
	// kick asks the push loop to push now, after the reward address changed.
	kick chan struct{}
	// optOut is the last survey with its reward address removed, pushed once
	// after the address was deleted so the reward system stops paying it.
	optOut visorconfig.Survey
}

// logServerState holds log server API references for health stats.
type logServerState struct {
	api      *logserver.API
	localAPI *logserver.API // localhost log server (optional)
}

// Close stack: tracks cleanup functions pushed during initialization.

type closeFn func() error

type closer struct {
	src string
	fn  closeFn
}

func (v *Visor) pushCloseStack(src string, fn closeFn) {
	v.initLock.Lock()
	defer v.initLock.Unlock()
	v.closeStack = append(v.closeStack, closer{src, fn})
}

// MasterLogger returns the underlying master logger (currently contained in visor config).
func (v *Visor) MasterLogger() *logging.MasterLogger {
	return v.conf.MasterLogger()
}

// reload hands a new config to the run that owns v, which closes v fully before starting
// the next visor, so the two never hold the same ports or files.
func reload(v *Visor) error {
	if v.opts.LoadConfig == nil || v.opts.reloadConfigs == nil {
		return errors.New("cannot reload: the visor was started with a config it cannot read again")
	}
	conf, err := v.opts.LoadConfig()
	if err != nil {
		return fmt.Errorf("cannot reload: %w", err)
	}
	select {
	case v.opts.reloadConfigs <- conf:
		return nil
	default:
		return errors.New("cannot reload: a reload is already pending")
	}
}

// Run is the entry point for pkg/services/visor and the standalone command. Canceling
// parentCtx makes the visor unwind cleanly.
func Run(parentCtx context.Context, conf *visorconfig.V1, opts Options) error {
	return run(parentCtx, conf, opts)
}

// preflightSingleInstance refuses to start when a visor already serves cli_addr, which
// would otherwise fail deep in init with an opaque bind error.
func preflightSingleInstance(conf *visorconfig.V1, log logging.FieldLogger) error {
	addr := conf.CLIAddr
	if addr == "" {
		return nil // no local RPC configured — nothing to probe
	}
	// The visor serves its local RPC over TCP on cli_addr (init_apps.go).
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return nil // nothing listening → free to start
	}
	// Something answered. Identify it over the visor RPC before deciding.
	rc := visorapi.NewRPCClient(log, conn, visorapi.RPCPrefix, 5*time.Second)
	defer rc.Close() //nolint:errcheck
	ov, oerr := rc.Overview()
	if oerr != nil {
		return fmt.Errorf("visor RPC address %s is already in use by a non-visor process (%v); "+
			"free it or set a different cli_addr before starting", addr, oerr)
	}
	return fmt.Errorf("a visor is already running on %s (pk %s); refusing to start a second instance — "+
		"run `skywire cli visor halt` first, or give this visor its own cli_addr", addr, ov.PubKey)
}

// run serves both the cobra command and the supervisor. Each Reload ends the visor and
// starts the next one in the same call.
func run(parentCtx context.Context, conf *visorconfig.V1, opts Options) error {
	// The log hook JSON-encodes each entry under a global mutex, so it captures info and above.
	// log_hook_level restores debug. See logstore.DefaultHookLevel.
	store, hook := logstore.MakeStoreLevel(runtimeLogMaxEntries, logging.HookLevel(conf.LogHookLevel, logstore.DefaultHookLevel))
	mLog.AddHook(hook)

	// logBroadcaster fans log entries out to gRPC StreamAppLogs subscribers. It attaches to both
	// loggers so every PackageLogger entry is visible.
	logBroadcaster := logging.NewBroadcaster()
	mLog.AddHook(logBroadcaster)

	opts.reloadConfigs = make(chan *visorconfig.V1, 1)
	opts.meterReport = new(atomic.Pointer[visorapi.NetworkEvent])
	for {
		next, err := runUntilReload(parentCtx, conf, opts, store, hook, logBroadcaster)
		if err != nil || next == nil {
			return err
		}
		mLog.Info("Reloading visor.")
		conf = next
		opts.LaunchBrowser = false // the browser was opened on the first start
	}
}

// runUntilReload runs one visor until parentCtx ends, a signal or Reload. On Reload it
// returns the next config after everything it started is shut down.
func runUntilReload(parentCtx context.Context, conf *visorconfig.V1, opts Options, store logstore.Store, hook logging.Hook, logBroadcaster *logging.Broadcaster) (*visorconfig.V1, error) {
	runCtx, runCancel := context.WithCancel(parentCtx)
	defer runCancel()

	gcmon.Configure(conf.GCTraceSamples)
	gcmon.Default()
	stopPProf := dmsgcmdutil.InitPProf(mLog.PackageLogger("pprof"), opts.PprofMode, opts.PprofAddr, noise.GetCacheStats)
	defer stopPProf()

	conf.MasterLogger().AddHook(hook)
	conf.MasterLogger().AddHook(logBroadcaster)

	if opts.NoHypervisors {
		conf.Hypervisors = []cipher.PubKey{}
	}

	pubkey := cipher.PubKey{}
	for _, pubkeyString := range opts.Hypervisors {
		if err := pubkey.Set(pubkeyString); err != nil {
			mLog.Warnf("Cannot add %s PK as remote hypervisor PK due to: %s", pubkeyString, err)
			continue
		}
		mLog.Infof("%s PK added as remote hypervisor PK", pubkeyString)
		conf.Hypervisors = append(conf.Hypervisors, pubkey)
	}

	if opts.LogLevel != "" {
		//validate & set log level
		_, err := logging.LevelFromString(opts.LogLevel)
		if err != nil {
			mLog.WithError(err).Error("Invalid log level specified: ", opts.LogLevel)
			opts.LogLevel = ""
		} else {
			// Applied in NewVisor; never copied into conf (see there).
			mLog.Info("setting log level to: ", opts.LogLevel)
		}
	}

	// Fail fast if another visor is already up on our cli_addr, before we race
	// it for the transport UDP socket and hypervisor HTTP port.
	if err := preflightSingleInstance(conf, mLog); err != nil {
		mLog.Error(err)
		return nil, err
	}

	// hypervisor.wasm_serve serves the wasm-visor PWA from this process, best-effort.
	// wasmVisor is the visor it refreshes its module through, once that is up.
	var wasmVisor atomic.Pointer[Visor]
	if conf.Hypervisor != nil && conf.Hypervisor.WasmServe != nil && conf.Hypervisor.WasmServe.Addr != "" {
		ws := conf.Hypervisor.WasmServe
		go func() {
			if err := ServeWasm(runCtx, WasmServeConfig{
				Addr:         ws.Addr,
				TLS:          ws.TLS,
				TLSCert:      ws.TLSCert,
				TLSKey:       ws.TLSKey,
				Harness:      ws.Harness,
				Password:     ws.Password,
				ExecWasmPath: ws.ExecWasm,
				module: func() *wasmModuleRefresher {
					if v := wasmVisor.Load(); v != nil {
						return v.wasmModule()
					}
					return nil
				},
				DeskHelpTerminal: ws.DeskHelpTerminal,
				DeskDocsPort:     ws.DeskDocsPort,
				BrowseSuffix:     ws.BrowseSuffix,
				BrowseOriginAddr: ws.BrowseOriginAddr,
				VOrigin:          ws.VOrigin,
				// Without this ServeWasm logs to a standalone logger that never reaches the visor log file.
				Log: mLog.PackageLogger("wasm-serve"),
			}); err != nil {
				mLog.WithError(err).Error("wasm-serve failed")
			}
		}()
	}

	// Open the uptime recorder before NewVisor so an init panic still records the session and
	// version. Failure is non-fatal and only loses /uptime/*.
	uptimeRec, uptimeErr := serviceuptime.New(
		filepath.Join(conf.LocalPath, "uptime.db"),
		serviceuptime.Config{
			Service: "skywire-visor",
			Version: buildinfo.Version(),
			Commit:  buildinfo.Commit(),
		},
	)
	if uptimeErr != nil {
		mLog.WithError(uptimeErr).Warn("Service-self uptime recorder unavailable")
	} else {
		defer func() { _ = uptimeRec.Close() }() //nolint:errcheck
	}

	ctx, cancel := cmdutil.SignalContext(runCtx, mLog)
	defer cancel()
	// A reload can arrive while NewVisor is still starting, so it is watched
	// from here rather than after startup.
	var nextConf atomic.Pointer[visorconfig.V1]
	go func() {
		select {
		case c := <-opts.reloadConfigs:
			mLog.Info("Reload requested; stopping the visor.")
			nextConf.Store(c)
			cancel()
		case <-ctx.Done():
		}
	}()

	vis, ok := NewVisor(ctx, conf, opts, logBroadcaster, store)
	wasmVisor.Store(vis)
	if !ok {
		select {
		case <-ctx.Done():
			mLog.Info("Visor closed early.")
		default:
			return nil, fmt.Errorf("failed to start visor")
		}
		return nextConf.Load(), nil
	}

	if uptimeRec != nil {
		vis.SetUptimeRecorder(uptimeRec)
		uptimeRec.Start()
	}

	stopVisorFnMx.Lock()
	stopVisorFn = func() {
		if err := vis.Close(); err != nil {
			mLog.WithError(err).Error("Visor closed with error.")
		}
		cancel()
	}
	stopVisorFnMx.Unlock()
	// logBroadcaster and logstore are installed inside NewVisor, before module init, so no
	// wiring is needed here.
	if opts.LaunchBrowser {
		if conf.Hypervisor == nil {
			mLog.Errorln("Hypervisor not started - hypervisor UI unavailable")
		} else {
			runBrowser(getHVAddr(conf))
		}
	}
	<-ctx.Done()
	if err := vis.Close(); err != nil {
		mLog.WithError(err).Error("Visor closed with error.")
	}
	return nextConf.Load(), nil
}

// NewVisor constructs a Visor. logBcast and logStore are installed before module init,
// because RPC binds during init and log queries would hit nil. Both may be nil.
func NewVisor(ctx context.Context, conf *visorconfig.V1, opts Options, logBcast *logging.Broadcaster, logStore logstore.Store) (*Visor, bool) {
	if opts.ForceColor {
		setForceColor(conf)
	}

	rawTCPForwards, err := rawTCPForwardsLoad(filepath.Join(conf.LocalPath, "raw_tcp_forwards.json"))
	if err != nil {
		conf.MasterLogger().PackageLogger("visor").WithError(err).Warn("Failed to read the saved forwards to remote ports")
	}

	v := &Visor{
		log:                       conf.MasterLogger().PackageLogger("visor"),
		conf:                      conf,
		opts:                      opts,
		dmsgHTTPReady:             make(chan struct{}),
		initLock:                  new(sync.RWMutex),
		closeMu:                   new(sync.RWMutex),
		isServicesHealthy:         newInternalHealthInfo(),
		isUptimeTrackerHealthy:    newInternalHealthInfo(),
		isAutoconnectHealthy:      newInternalHealthInfo(),
		isTransportabilityHealthy: newInternalHealthInfo(),
		connectedHypervisors:      make(map[cipher.PubKey]bool),
		peerWhitelist:             newPeerWhitelist(conf),
		requestLog:                proxystatus.NewRequestLog(statusRequestsKept),
		hypervisorCancels:         make(map[cipher.PubKey]context.CancelFunc),
		allowed: allowedPortsState{
			ports: make(map[int]bool),
			mu:    new(sync.RWMutex),
		},
		forwardedPorts:   NewForwardedPorts(filepath.Join(conf.LocalPath, "forwarded_ports.json")),
		rawTCPForwards:   rawTCPForwards,
		dmsgServersCache: NewDmsgServersCache(filepath.Join(conf.LocalPath, "dmsg_servers.json")),
		dmsgFwdListeners: make(map[int]context.CancelFunc),
		udpClientBridges: make(map[int]*UDPBridge),
		dmsgTracker: dtmState{
			ready: make(chan struct{}),
		},
		stun: stunState{
			ready: make(chan struct{}),
		},
		arSelf: newARSelfState(),
		ping: pingState{
			conns: make(map[PingRouteRef]ping),
			mu:    new(sync.Mutex),
		},
		dmsgPing: dmsgPingState{
			conns: make(map[cipher.PubKey]ping),
			mu:    new(sync.Mutex),
		},
		survey: surveyState{
			mu:   new(sync.RWMutex),
			kick: make(chan struct{}, 1),
		},
		dmsgLatency: dmsgLatencyState{
			servers: make(map[cipher.PubKey]time.Duration),
		},
		// Always present so any servicedisc client built during init can take it. It stays inert
		// until initSDRegCXO attaches a publisher.
		sdEntryMirror: newSDEntryMirror(),
	}
	v.meterReportRestore()
	v.ptyWhitelist = newPtyWhitelist(conf, v.peerWhitelist)
	v.watchSkyenv()
	v.isServicesHealthy.init()
	v.isUptimeTrackerHealthy.init()
	v.isAutoconnectHealthy.init()
	v.isTransportabilityHealthy.init()

	// An absent log_level uses skyenv.LogLevel, not debug. --loglvl wins over the config but is
	// never stored in it, or a later Flush would keep it after the flag was gone.
	logLevel := conf.LogLevel
	if opts.LogLevel != "" {
		logLevel = opts.LogLevel
	}
	if logLevel == "" {
		logLevel = skyenv.LogLevel
	}
	if logLvl, err := logging.LevelFromString(logLevel); err != nil {
		v.log.WithError(err).Warn("Failed to read log level from config.")
	} else {
		setLogLevel(v.conf.MasterLogger(), logLvl)
	}

	v.ctx = ctx
	// Install the log broadcaster and logstore before module init, or log queries that arrive
	// during startup get an error or segfault on a nil logstore.
	v.forwardAccess = accesslog.New(v.conf.MasterLogger().PackageLogger(accesslog.Module))
	v.logBcast = logBcast
	v.logstore = logStore
	v.services = NewServiceRegistry()
	v.services.SetSelfDialFallback(v.selfDialForwarded)
	// Built here rather than as an init module, so an app publishing early never finds a nil hub.
	v.notifyHub = NewNotifyHub(v.conf.MasterLogger().PackageLogger("visor:notify"))
	v.startedAt = time.Now()
	v.startupComplete = make(chan struct{})

	// Set Go memory limit based on config
	applyMemoryLimit(v.log, conf.MemoryLimit)
	// Platform GC default (wasm keeps its heap peak forever; see gctune_js.go).
	applyGCTuning(v.log)
	if opts.StoreLog {
		storeLog(conf, opts.LogJSON)
	}
	log := v.MasterLogger().PackageLogger("visor:startup")
	v.startFlightRecorder()
	log.WithField("public_key", conf.PK).
		Info("Begin startup.")
	ctx = context.WithValue(ctx, visorKey, v)
	v.runtimeErrors = make(chan error)
	ctx = context.WithValue(ctx, runtimeErrsKey, v.runtimeErrors)
	if opts.DmsgServer != "" {
		// dmsg.Client.serve() reads the string key "dmsgServer" to pin discovery to one server. A
		// private struct key would silently disable pinning.
		ctx = context.WithValue(ctx, "dmsgServer", opts.DmsgServer) //nolint:staticcheck // SA1029: matches dmsg.Client's existing string key
		if opts.DmsgServerAddr != "" {
			// For --dmsg-server pk@host:port, serve() also reads "dmsgServerAddr" and dials
			// it directly, skipping discovery.
			ctx = context.WithValue(ctx, "dmsgServerAddr", opts.DmsgServerAddr) //nolint:staticcheck // SA1029: matches dmsg.Client's existing string key
		}
	}
	// A cancelable child ctx lets Suspend cancel all network modules without touching the
	// signal ctx. Resume rebuilds it.
	v.networkCtx, v.networkCancel = context.WithCancel(ctx)
	ctx = v.networkCtx
	// Register before module init, or an autostarted internal app would miss it and dial
	// cli_addr for good. API methods nil-guard subsystems that do not exist yet.
	visorapi.RegisterLocalAPI(v)
	v.pushCloseStack("visor.local_api", func() error { visorapi.UnregisterLocalAPI(v); return nil })
	mods := registerModules(v.MasterLogger())
	var mainModule visorinit.Module
	if v.conf.Hypervisor == nil {
		mainModule = mods.vis
	} else {
		log.Info("main module set to hypervisor")

		mainModule = mods.hv
	}
	// run Transport module in a non blocking mode
	go mods.tm.InitConcurrent(ctx)
	mainModule.InitConcurrent(ctx)
	if err := mainModule.Wait(ctx); err != nil {
		select {
		case <-ctx.Done():
		default:
			log.WithError(err).Error("Module init failed; shutting down.")
		}
		// Run the close stack even on failure, or goroutines and listeners started by the partial
		// init leak until the process dies.
		if cerr := v.Close(); cerr != nil {
			log.WithError(cerr).Error("Visor closed with error.")
		}
		return nil, false
	}
	if err := mods.tm.Wait(ctx); err != nil {
		select {
		case <-ctx.Done():
		default:
			log.WithError(err).Error("Transport module init failed; shutting down.")
		}
		if cerr := v.Close(); cerr != nil {
			log.WithError(cerr).Error("Visor closed with error.")
		}
		return nil, false
	}
	// todo: rewrite to be infinite concurrent loop that will watch for
	// module runtime errors and act on it (by stopping visor for example)
	if !v.processRuntimeErrs() {
		return nil, false
	}
	log.Info("Startup complete.")
	close(v.startupComplete)
	return v, true
}

func (v *Visor) processRuntimeErrs() bool {
	ok := true
	for {
		select {
		case err := <-v.runtimeErrors:
			v.log.Error(err)
			ok = false
		default:
			return ok
		}
	}
}

// isStunReady reports whether a STUN verdict can be read, meaning the channel is closed AND
// a client exists. A browser visor closes it with a nil client.
func (v *Visor) isStunReady() bool {
	select {
	case <-v.stun.ready:
		return v.stun.client.Load() != nil
	default:
		return false
	}
}

func initLogger() *logging.MasterLogger {
	mLog := logging.NewMasterLogger()
	return mLog
}

func getHVAddr(conf *visorconfig.V1) string {
	if conf.Hypervisor == nil {
		return ""
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(conf.Hypervisor.HTTPAddr))
	if err != nil {
		return ""
	}
	// a UI that listens on every address is opened on this computer
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	scheme := "http://"
	if conf.Hypervisor.EnableTLS {
		scheme = "https://"
	}
	return scheme + net.JoinHostPort(host, port)
}

// runBrowser opens the hypervisor interface in the browser as soon as it answers.
func runBrowser(addr string) {
	log := mLog.PackageLogger("visor:launch-browser")
	go func() {
		// a slow computer needs more than a minute
		if !hypervisorUIWait(addr, 3*time.Minute) {
			log.Error("Cannot open hypervisor in browser: it does not answer")
			return
		}
		if err := webbrowser.Open(addr); err != nil {
			log.WithError(err).Error("webbrowser.Open failed")
		}
	}()
}

// hypervisorUIWait waits until something listens at the address of a URL.
func hypervisorUIWait(addr string, timeout time.Duration) bool {
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" {
		return false
	}
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		conn, err := net.DialTimeout("tcp", u.Host, time.Second)
		if err != nil {
			continue
		}
		_ = conn.Close() //nolint:errcheck,gosec
		return true
	}
	return false
}

// Close safely stops spawned Apps and Visor.
func (v *Visor) Close() error {
	if v == nil {
		return nil
	}
	// TODO wait with a timeout for each module to initialize, then try to stop it.

	log := v.MasterLogger().PackageLogger("visor:shutdown")
	log.Info("Begin shutdown.")
	defer flightrec.Stop()

	if v.cxoSubMgr != nil {
		v.cxoSubMgr.Close()
	}

	// Tell the hypervisors this is a restart, before their links go.
	v.sayGoodbye(byeRestarting)

	// Cleanly close ongoing raw TCP forward conns
	for _, forwardConn := range appnet.GetAllRawTCPForwardConns() {
		err := forwardConn.Close()
		if err != nil {
			log.WithError(err).Warn("Forward conn stopped with unexpected result.")
			continue
		}
	}

	// Copy the close stack under initLock, because Suspend and Resume change it concurrently
	// and indexing it would panic. Run the closers unlocked.
	v.initLock.RLock()
	closeStack := append([]closer(nil), v.closeStack...)
	v.initLock.RUnlock()

	for i, cl := range slices.Backward(closeStack) {

		start := time.Now()
		errCh := make(chan error, 1)
		t := time.NewTimer(moduleShutdownTimeout)

		log := v.MasterLogger().PackageLogger(fmt.Sprintf("visor:shutdown:%s", cl.src)).
			WithField("func", fmt.Sprintf("[%d/%d]", i+1, len(closeStack)))
		log.Debug("Shutting down module...")

		go func(cl closer) {
			errCh <- cl.fn()
			close(errCh)
		}(cl)

		select {
		case err := <-errCh:
			t.Stop()
			if err != nil {
				log.WithError(err).WithField("elapsed", time.Since(start)).Warn("Module stopped with unexpected result.")
				continue
			}
			log.WithField("elapsed", time.Since(start)).Debug("Module stopped cleanly.")

		case <-t.C:
			log.WithField("elapsed", time.Since(start)).Error("Module timed out.")
		}
	}
	v.processRuntimeErrs()
	log.Info("Shutdown complete. Goodbye!")
	v = nil
	return nil
}

func (v *Visor) isDTMReady() bool {
	select {
	case <-v.dmsgTracker.ready:
		return true
	default:
		return false
	}
}

// SetLogstore sets visor runtime logstore
func (v *Visor) SetLogstore(store logstore.Store) {
	v.logstore = store
}

// SetLogBroadcaster stores the log Broadcaster so the gRPC adapter can subscribe to it.
func (v *Visor) SetLogBroadcaster(b *logging.Broadcaster) {
	v.logBcast = b
}

// SubscribeLogs subscribes to entries matching the filter. It returns nil channel and
// cancel when no broadcaster is installed.
func (v *Visor) SubscribeLogs(f logging.Filter, capacity int) (<-chan *logging.Entry, func() uint64) {
	if v.logBcast == nil {
		return nil, func() uint64 { return 0 }
	}
	return v.logBcast.Subscribe(f, capacity)
}

// RecentAppEvents returns appName's recent events and log lines at minLevel or more severe,
// oldest first. Empty slices, not an error, when none.
func (v *Visor) RecentAppEvents(appName string, minLevel logging.Level) (events, logs []logging.Record) {
	if v.logBcast == nil {
		return nil, nil
	}
	return v.logBcast.RecentByApp(appName, minLevel)
}

// RecentAppLogMerged returns appName's events and logs in one time-ordered slice (oldest
// first), filtered by minLevel. `cli proxy log` prints it.
func (v *Visor) RecentAppLogMerged(appName string, minLevel logging.Level) []logging.Record {
	if v.logBcast == nil {
		return nil
	}
	return v.logBcast.RecentMerged(appName, minLevel)
}

// SubscribeGroupMessages streams new group messages, without backlog, dropping and counting
// overflow. It returns nil and a no-op cancel when grouping is off.
func (v *Visor) SubscribeGroupMessages(capacity int) (<-chan visorapi.GroupMessage, func() uint64) {
	v.initLock.RLock()
	inbox := v.grouping.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return nil, func() uint64 { return 0 }
	}
	sub := inbox.subscribe(capacity)
	return sub.ch, func() uint64 {
		inbox.unsubscribe(sub)
		return sub.dropCount.Load()
	}
}

// SnapshotGroupMessagesAfter returns buffered messages with TS > since, at most
// groupInboxCap. It must stay strictly greater-than, or dedup redelivers the cursor message.
func (v *Visor) SnapshotGroupMessagesAfter(since time.Time) []visorapi.GroupMessage {
	v.initLock.RLock()
	inbox := v.grouping.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return nil
	}
	return inbox.snapshotAfter(since)
}

// SnapshotGroupHistoryAfter returns persisted messages with TS > since (strictly, for dedup)
// to backfill gaps beyond the inbox ring. Nil means no history is available.
func (v *Visor) SnapshotGroupHistoryAfter(groupID string, since time.Time) []visorapi.GroupMessage {
	v.initLock.RLock()
	hist := v.grouping.history
	v.initLock.RUnlock()
	if hist == nil {
		return nil
	}
	msgs, err := hist.ListGroupSince(groupID, since)
	if err != nil {
		v.log.WithError(err).WithField("group", groupID).
			Debug("grouping: history-since fetch failed; stream falls back to inbox-only")
		return nil
	}
	return msgs
}

// tpDiscClient is a convenience function to obtain transport discovery client.
func (v *Visor) tpDiscClient() transport.DiscoveryClient {
	return v.tpM.Conf.DiscoveryClient
}

// LocalPK returns this visor's public key. Used by gRPC handlers that need
// to default the source PK on calc-route style requests.
func (v *Visor) LocalPK() cipher.PubKey {
	return v.conf.PK
}

// FetchAllTransportEntries merges TPD's transports with the local ones, which TPD may lag.
// Dedup is by transport ID, preferring TPD's entry for its label and QoS data.
func (v *Visor) FetchAllTransportEntries(ctx context.Context) ([]*transport.Entry, error) {
	tpD := v.tpDiscClient()
	if tpD == nil {
		return nil, errors.New("transport discovery client not available")
	}
	entries, err := tpD.GetAllTransports(ctx)
	if err != nil {
		return nil, err
	}

	if v.tpM == nil {
		return entries, nil
	}

	seen := make(map[uuid.UUID]struct{}, len(entries))
	for _, e := range entries {
		if e != nil {
			seen[e.ID] = struct{}{}
		}
	}
	v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp == nil {
			return true
		}
		if _, dup := seen[tp.Entry.ID]; dup {
			return true
		}
		seen[tp.Entry.ID] = struct{}{}
		entry := tp.Entry
		entries = append(entries, &entry)
		return true
	})
	return entries, nil
}

func storeLog(conf *visorconfig.V1, logJSON bool) {
	logPath := conf.LocalPath + "/log"
	logFile := logPath + "/skywire.log"

	// Create log directory with readable permissions for log access
	if err := os.MkdirAll(logPath, 0750); err != nil { //nolint:gosec
		mLog.WithError(err).Warn("Failed to create log directory")
	}

	// Mirror unrecovered panics to skywire-crash.log as well as stderr. They bypass logrus, and
	// recover cannot catch background goroutines. The next boot reports the file.
	crashPath := logPath + "/skywire-crash.log"
	if prev, err := os.Stat(crashPath); err == nil && prev.Size() > 0 {
		mLog.PackageLogger("visor").Warnf(
			"previous run recorded a crash — full traceback in %s (%d bytes)", crashPath, prev.Size())
	}
	if cf, err := os.OpenFile(crashPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err != nil { //nolint:gosec
		mLog.WithError(err).Warn("Failed to open crash-output file; panics will print to stderr only")
	} else {
		if err := logging.CrashOutputTo(cf); err != nil {
			mLog.WithError(err).Warn("Failed to set crash output; panics will print to stderr only")
		}
		_ = cf.Close() //nolint:errcheck // SetCrashOutput dup'd the fd; this handle is no longer needed
	}

	// Pre-create or fix permissions on the log file to make it readable
	// This is important when running as root in a directory not owned by root
	if _, err := os.Stat(logFile); errors.Is(err, fs.ErrNotExist) {
		// Create new file with readable permissions
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY, 0644) //nolint:gosec
		if err == nil {
			if err := f.Close(); err != nil {
				mLog.WithError(err).Warn("Failed to close log file")
			}
		}
	} else if err == nil {
		// Fix permissions on existing file
		_ = os.Chmod(logFile, 0644) //nolint:gosec,errcheck
	}

	hook := appserver.LogFileHook(logFile)
	for _, logger := range []*logging.MasterLogger{mLog, conf.MasterLogger()} {
		// After a reload mLog has it already.
		if !slices.Contains(logger.HookList(), hook) {
			logger.AddHook(hook)
		}
	}

	if logJSON {
		addJSONLogHook(conf)
	}
}

// addJSONLogHook also writes each log entry to <local_path>/log/skywire.jsonl, keeping the
// fields so they can be queried. Opt-in (--log-json) as it doubles writes.
func addJSONLogHook(conf *visorconfig.V1) {
	path := conf.LocalPath + "/log/skywire.jsonl"
	hook := newJSONLogHook(path)
	mLog.Hooks.Add(hook)
	conf.MasterLogger().Hooks.Add(hook)
	mLog.PackageLogger("visor").WithField("path", path).
		Info("Writing structured JSON log lines alongside the text log.")
}

// newJSONLogHook builds the JSON-lines hook for path. Split out so a test
// can assert the on-disk shape without a running visor.
func newJSONLogHook(path string) logging.Hook {
	return logging.NewFormatterHook(&lumberjack.Logger{
		Filename:   path,
		MaxSize:    1,
		MaxBackups: 1,
		MaxAge:     1,
	}, logging.TraceLevel, &logging.JSONFormatter{
		// RFC3339 with nanoseconds: the text log is second-resolution, too
		// coarse to order a boot sequence.
		TimestampFormat: time.RFC3339Nano,
	})
}

func setForceColor(conf *visorconfig.V1) {
	conf.MasterLogger().SetFormatter(&logging.TextFormatter{
		FullTimestamp:      true,
		AlwaysQuoteStrings: true,
		QuoteEmptyFields:   true,
		ForceFormatting:    true,
		DisableColors:      false,
		ForceColors:        true,
	})

	mLog.SetFormatter(&logging.TextFormatter{
		FullTimestamp:      true,
		AlwaysQuoteStrings: true,
		QuoteEmptyFields:   true,
		ForceFormatting:    true,
		DisableColors:      false,
		ForceColors:        true,
	})
}

// HealthStatsProvider implementation for logserver

// GetTransportTypeCounts counts live transports by actual network type, excluding "user"
// labeled ones. Keys come from the transports present.
func (v *Visor) GetTransportTypeCounts() map[string]int {
	if v.tpM == nil {
		return nil
	}

	// Get transports that are not user-created (skycoin + automatic labels)
	tps := v.tpM.GetTransportsByLabels(transport.LabelSkycoin, transport.LabelAutomatic)
	counts := make(map[string]int)
	for _, tp := range tps {
		counts[string(tp.Type())]++
	}
	return counts
}

// GetTransportCounts returns STCPR and SUDPH counts, excluding "user" labeled ones. It is
// kept for backward compatibility with GetTransportTypeCounts.
func (v *Visor) GetTransportCounts() (stcpr, sudph int) {
	counts := v.GetTransportTypeCounts()
	return counts[string(tptypes.STCPR)], counts[string(tptypes.SUDPH)]
}

// DmsgSessionCount is the visor's sessions with dmsg servers.
func (v *Visor) DmsgSessionCount() int {
	if v.dmsgC == nil {
		return 0
	}
	return len(v.dmsgC.AllSessions())
}

// DmsgServerHealth is the load of the dmsg server this visor runs, or nil.
func (v *Visor) DmsgServerHealth() *httputil.DmsgServerHealth {
	srv := v.dmsgSrv.Load()
	if srv == nil {
		return nil
	}
	st := srv.Stats()
	return httputil.DmsgServerHealthOf(st.ClientSessions, st.PeerSessions, st.ActiveStreams, st.StreamsRelayed, st.BytesUp, st.BytesDown)
}

// GetNetworkTypes returns the network types used by the visor.
func (v *Visor) GetNetworkTypes() []string {
	types, err := v.TransportTypes()
	if err != nil {
		return nil
	}
	return types
}
