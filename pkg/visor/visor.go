// Package visor pkg/visor/visor.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
	runtimeLogMaxEntries  = 300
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

	// svcFetch is the short-lived cache in front of FetchServiceData for the
	// service-discovery lists, with one fetch in flight per key. See
	// svcFetchCached.
	svcFetch svcFetchCache

	// Suspend/Resume state. Suspend tears down every network subsystem
	// but keeps the local CLI RPC listener (cli.listener/cli.grpc) alive
	// so Resume can arrive; Resume re-runs the module graph. See
	// api_suspend.go. cliLocalUp guards initCLI's once-only local-listener
	// setup so a Resume re-run only re-creates the dmsg/transport-bound
	// RPC surfaces. networkCtx is a cancelable parent for all network
	// modules; Suspend cancels it so ctx-honoring goroutines unwind.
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

	// dmsgWL is the live, in-memory whitelist shared with the running
	// pty.Host and (when scp is enabled) dmsgscp.Host. VisorCat's
	// listen-mode auth reads this same reference so runtime mutations
	// made via pty.WhitelistGateway are honored without rebuilding
	// from v.conf. Mirrors scp's precedence: when Dmsgscp.Whitelist is
	// non-empty, this holds the scp-specific list (so cat behaves like
	// scp); otherwise it holds the dmsgpty list that scp also reuses.
	// nil when initDmsgpty was skipped (Dmsgpty config absent).
	dmsgWL pty.Whitelist

	// dmsgPty is the live pty.Host instance, exposed so the visor
	// RPC layer can drive remote pty operations (Exec, list) without
	// going back through the host's CLI control listener (the unix
	// socket / TCP loopback the standalone dmsgpty-cli uses). nil when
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
	// dmsgSharedLis is the transport port's cmux branch for dmsg sessions,
	// handed to the in-process dmsg server so it shares the visor's TCP port.
	// nil when the server is off, keyed separately, or pinned to its own address.
	dmsgSharedLis net.Listener
	// dmsgFactory is the transport ClientFactory, kept so the co-resident dmsg
	// server can register its WebSocket and QUIC handlers on the shared port
	// once it is up (see initDmsgServer). Only set when the port is actually
	// shared.
	dmsgFactory interface {
		SetDmsgWSHandler(any)
		SetDmsgQUICServer(any) (net.Addr, error)
		SetDmsgWTServer(srv any, advertise func(addr net.Addr, certHash, nextCertHash [32]byte)) (bool, error)
	}
	// dmsgSrvRole records the in-process dmsg server that actually started
	// (nil = none), so `visor state --select roles` can report the running
	// server's key and address rather than only what the config asked for.
	dmsgSrvRole atomic.Pointer[visorapi.DmsgServerRole]

	// dmsgSelfOnly is set when the visor's own-key dmsg server is the only one it
	// knows, so its client connects to that server and nothing waits for the client first.
	dmsgSelfOnly bool

	// dmsgSrv is the running own-key in-process dmsg server, kept so the
	// state API can report the clients CONNECTED TO it. Every co-resident
	// visor+server ("hub") runs this mode; config_path mode keeps the server
	// inside an unexported service type and stores nothing here.
	dmsgSrv atomic.Pointer[dmsg.Server]

	// pinnedProxyExit is the skysocks-client --srv key the config carried at
	// BOOT, recorded by initLauncher before anything can re-point the app.
	// nil when the client did not autostart on a pinned exit. Read by Apps()
	// so `proxy status` can say which exit was configured when the app is
	// running on a different one.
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
	// when module is failed it pushes its error to this channel
	// used by init and shutdown to show/check for any residual errors
	// produced by concurrent parts of modules
	runtimeErrors chan error

	// Aggregate health flag — set by ALL subsystems; any one unhealthy
	// flips it to connecting. Kept for backward compatibility with the
	// /visors/{pk}/health API response.
	isServicesHealthy *internalHealthInfo
	// Per-subsystem health flags so the UI can show which subsystem is
	// actually unhealthy instead of one generic "services" label.
	isUptimeTrackerHealthy    *internalHealthInfo
	isAutoconnectHealthy      *internalHealthInfo
	isTransportabilityHealthy *internalHealthInfo
	remoteVisors              map[cipher.PubKey]Conn // remote hypervisors the visor is attempting to connect to
	connectedHypervisors      map[cipher.PubKey]bool // remote hypervisors the visor is currently connected to
	// peerWhitelist is the shared "who may manage this visor" set
	// consulted live by every management surface (dmsgpty, dmsgscp,
	// /pty web terminal, transport-RPC / dmsg-gRPC / dmsg visor-RPC).
	// Seeded from config; extended at runtime when a connected
	// hypervisor pushes its own hypervisors. See peer_whitelist.go.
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
	// hypervisorCancels holds the per-hypervisor context.CancelFunc
	// installed by AddHypervisor, keyed by the remote hypervisor PK.
	// RemoveHypervisor looks up the cancel func and invokes it; the
	// goroutine's deferred delete from connectedHypervisors completes
	// the teardown. Populated only for runtime-added hypervisors
	// (those that came through AddHypervisor / RPC); config-loaded
	// hypervisors take a different path that doesn't enter this map.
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
	// forwardAccess writes who visits the forwarded ports and sites.
	forwardAccess *accesslog.Log

	// Persisted dmsg-server discovery entries — survives restarts so the
	// bootstrap direct client uses the addresses last learned from
	// dmsg-discovery, not the (potentially stale) addresses in skywire.json.
	dmsgServersCache *DmsgServersCache

	// deploySvcMu serializes applying the deployment's services config: the
	// conf service's CXO feed and the hourly dmsg-HTTP refresh can both
	// deliver one (see applyDeploymentServices).
	deploySvcMu sync.Mutex
	// deploySvcLast is the services config last applied, kept in memory as
	// well as on disk so a host that cannot write files (the browser) still
	// tells deployment values from operator ones. Guarded by deploySvcMu.
	deploySvcLast *visorconfig.Services

	// DMSG listeners for forwarded ports (dmsg=true). Each entry is a
	// function that closes the port's listeners.
	dmsgFwdMu        sync.Mutex
	dmsgFwdListeners map[int]context.CancelFunc

	// udpClientBridges holds active client-side faithful-UDP forwards
	// (#2607), keyed by the local UDP port they bind. Each bridges a
	// local UDP socket to a remote forwarded_ports.udp service via
	// DialPacket. Started by DialUDPForward, stopped by StopUDPForward.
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

	// arSelf caches our own AR-side bind state (one entry per transport
	// type, populated by the AR self-refresh loop). Used by ARSelfInfo
	// to answer the CLI without round-tripping AR.
	arSelf arSelfState

	// Visor-local telemetry tracker (nil if Stats.Disabled).
	// Owns the bbolt store at <local_path>/stats.db, samples
	// transport bw/latency and tier/service uptime once a minute,
	// and is read by the /stats/* HTTP handlers and the CXO
	// publisher.
	statsTracker *stats.Tracker

	// Service-self uptime recorder (nil when not wired). Owns the
	// bbolt store at <local_path>/uptime.db, refreshes the current
	// session row on a 60s tick, and surfaces both the visor's
	// running version and its session history via /uptime/* HTTP
	// endpoints. Distinct from statsTracker: this is for
	// "was-the-visor-itself-running" with version provenance, not
	// transport/tier/service uptime.
	uptimeRecorder *serviceuptime.Recorder

	// User-registered CXO TreeStore feeds keyed by name. Each feed
	// is its own dmsg listener on a distinct port; the system feed
	// (telemetry) is published separately by initStats and shows up
	// in ListCXOFeeds via systemCXOFeed below.
	cxoUserFeeds   map[string]*cxoUserFeed
	cxoUserFeedsMu sync.Mutex

	// systemCXOPub is the telemetry/tp-list feed publisher (the one
	// initStats wires on skyenv.DmsgCXOPort and hands to the transport
	// manager as the TPD leaf publisher). Retained here — beyond being
	// closed in the stats close-stack — so CXOFeedStates can read its
	// live PublishState for `skywire cli visor state`. Guarded by
	// cxoUserFeedsMu. nil until initStats runs (or if Stats.Disabled).
	systemCXOPub *treestore.Publisher

	// tpdLeafPubReason records why the CXO transport-list snapshot
	// publisher was never handed to the transport manager (empty while it
	// is wired, or before initStats runs). Surfaced by
	// tpdLeafPublisherState in `visor state --select cxo`. Guarded by
	// cxoUserFeedsMu.
	tpdLeafPubReason string

	// tplistCXOPub is the DEDICATED transport-list discovery feed
	// publisher (the SECOND CXO node initStats wires under the same visor
	// identity PK on skyenv.DmsgVisorTPListCXOPort, carrying only the
	// compact tp-list snapshot leaf). Retained here — beyond being closed
	// in the stats close-stack — so CXOFeedStates can surface its live
	// PublishState alongside the telemetry feed. Guarded by
	// cxoUserFeedsMu. nil when the dedicated publisher didn't start and
	// initStats fell back to the combined telemetry feed.
	tplistCXOPub *treestore.Publisher

	// regCXOPub is the registration-over-CXO publisher (this visor's own
	// signed discovery entry, on DmsgDMSGDRegistrationCXOPort) — retained so
	// CXOFeedStates can surface its allowlist and, critically, its DENIED
	// subscribers. Without that, a dmsg-discovery whose subscribe is refused
	// is invisible: the visor logs nothing, dmsgd logs only the generic
	// "subscribe rejected", and registration silently stays on the HTTP PUT
	// path this feed exists to replace. Guarded by cxoUserFeedsMu.
	regCXOPub *treestore.Publisher

	// sdRegCXOPub is the SD-registration-over-CXO publisher (this visor's
	// live service-discovery entry set, on DmsgVisorSDRegCXOPort) — retained
	// for the same reason as regCXOPub: without its allowlist and DENIED
	// subscribers in `visor state`, a service-discovery whose subscribe is
	// refused is invisible from both ends. Guarded by cxoUserFeedsMu.
	sdRegCXOPub *treestore.Publisher

	// systemFeedServices are the services whose registrations ride the system
	// feed (system_feed_registrations.go). Guarded by cxoUserFeedsMu.
	systemFeedServices []string
	// sysFeedAnnounceOK is when the system feed last reached TPD, in Unix ns.
	sysFeedAnnounceOK atomic.Int64

	// sdEntryMirror holds the visor's live service-discovery entry set and
	// mirrors it onto the SD-registration CXO feed. Constructed in NewVisor
	// (never nil) and handed to every servicedisc client the visor builds,
	// so entries accumulate regardless of whether the CXO feed ever starts.
	// See init_sd_reg_cxo.go.
	sdEntryMirror *sdEntryMirror

	// gatedCXOFeeds registers the visor's service-consumed CXO publishers
	// (stats, tp-list, registration) together with the consuming service's
	// PK so their subscriber allowlists can be recomputed and re-applied
	// live whenever the peer whitelist changes (a hypervisor pushing its
	// own hypervisors via AddPtyWhitelist). See cxo_feed_allowlist.go.
	// Guarded by gatedCXOFeedsMu.
	gatedCXOFeeds   []gatedCXOFeed
	gatedCXOFeedsMu sync.Mutex

	// pairing holds the chat-pair feed manager + bbolt store +
	// inbound message ring. Populated by init_pairing.go after
	// dmsgC is up. nil when pairing is disabled (dmsgC absent or
	// init failed); RPC handlers surface ErrPairingDisabled.
	pairing pairingState

	// grouping holds the chat-group feed manager + bbolt store +
	// inbound message ring. Same shape as pairing, brought up by
	// init_group.go. nil when group chat is disabled.
	grouping groupState

	// voice is the skychat 1:1 voice-call manager (signaling over dmsg +
	// skynet on skyenv.SkychatVoiceSignalPort, RTP media over a skywire
	// conn). Brought up by init_voice.go; nil when dmsg is unavailable.
	voice *skycall.Manager

	// voiceAudio is the host app's microphone and speaker, borrowed over the
	// local API, when this visor has no audio device of its own to open — the
	// default on Android. nil when the visor uses a real local device (or
	// none at all); see init_voice.go.
	voiceAudio *skycall.Bridge

	// groupStreamSendCounter ticks once per successful stream.Send on
	// any rpcgrpc.StreamGroupMessages stream. Bumped from the gRPC
	// adapter (visorPingAdapter.IncGroupStreamSend) so the counter
	// aggregates across both PingServer instances (local CLI + dmsg
	// remote). Surfaced via GroupInfo.StreamSendCount alongside
	// DeliverCount + SubDropCount to localize drops between the
	// inbox layer and the CLI listener pipe.
	groupStreamSendCounter atomic.Uint64

	// Embedded DMSG Web resolver (nil if dmsg_web.enable is false).
	// Provides a localhost SOCKS5 proxy that resolves .dmsg hosts.
	embeddedDmsgWeb *EmbeddedDmsgWeb

	// Embedded Skynet Web resolver (nil if skynet_web.enable is false).
	// Like embeddedDmsgWeb but for .skynet hosts, dialed via the visor's router.
	embeddedSkynetWeb *EmbeddedSkynetWeb
	// Additional resolving proxies declared by the `resolvers` config list —
	// beyond the dmsg_web / skynet_web primaries above. Empty on every config
	// that doesn't use the list, which is the default. See
	// embedded_resolvers.go.
	embeddedResolvers []*embeddedResolver
	// Embedded SMTP→skywire bridge (nil if skymail_bridge.enable is false).
	// Accepts inbound SMTP from a co-located Postfix and dials peers via
	// the visor's dmsg client. Standalone hosts use cmd/smb.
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
	// hostedKeys holds the keys of the own-key services running in this visor,
	// which handleServerConn hands streams to. cipher.PubKey -> cipher.Sig,
	// the service's signature naming this visor as its host.
	hostedKeys sync.Map
	// svcHosts caches the host visor of each deployment service it dials.
	svcHosts serviceHosts
	// feedRedials spaces the moves of feed conns off dmsg (cxoRedial).
	feedRedials  feedRedials
	appDirectMux *transport.VStreamMux // direct skywire-network app dials (route ID 0); diag only
	// Shared VStreamMux for visor RPC over transport (VisorRPCPacket,
	// route ID 0). Used by BOTH the TransportRPCServer's Accept loop
	// AND by TransportRPCCall's outbound dial. Sharing one mux per
	// (tm, packet_type) is required because the transport.Manager
	// only routes incoming VisorRPCPacket frames to a single
	// registered handler (the mux's HandlePacket) — separate dial-side
	// muxes wouldn't receive response packets and would hang
	// indefinitely, which was the cause of every tp-rpc call timing
	// out before this was fixed.
	transportRPCMux *transport.VStreamMux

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

	// cxoSubMgr is the on-demand CXO subscription manager that owns
	// the network-visualizer / metrics-tab data feeds (SD services,
	// DMSG-D clients-by-server, TPD aggregates). Constructed in
	// initCXOSubscriptionManager when the hypervisor is enabled;
	// nil otherwise. Tabs that source CXO data call AcquireFor on
	// open and ReleaseFor on close.
	cxoSubMgr *CXOSubscriptionManager
	// routingPinOnce pins FeedTPDRouting on the first route calculation
	// (see cxoAwareTPD.getAllTransportsBase).
	routingPinOnce sync.Once
}

// pingState manages Skywire transport ping connections. Keyed by
// PingRouteRef (PK + RouteIndex) so multiple parallel routes to the
// same peer can coexist without overwriting each other — single-route
// callers use PingRoutePrimary(pk) (RouteIndex=0) and see no change.
type pingState struct {
	conns    map[PingRouteRef]ping
	mu       *sync.Mutex
	pcktSize int
}

// geoState caches geolocation data, and the public IP as observed by a
// connected dmsg server (resolvePublicIPForAR). The dmsg-observed IP is what
// the Overview prefers: it needs no UDP, so it works where STUN cannot — a
// browser (js/wasm) visor, or any UDP-blocked network.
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
	// Reward-push verdict: the outcome of the most recent survey PUSH to the reward
	// system (see reward_push.go). Surfaced in Summary so the hypervisor UI can show
	// reward eligibility — a rejected push is distinct from "no reward address set".
	// Guarded by mu.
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

// reload hands a freshly read config to the run that owns v. That run ends v
// with everything it started, listeners and uptime.db included, before it
// starts the next visor, so the two never hold the same ports or files.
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

// Run is the exported entry point used by pkg/services/visor. parentCtx
// becomes the parent of the SignalContext run() builds internally —
// when the multi-service supervisor cancels its ctx, the visor's
// signal-derived ctx cancels too and the visor unwinds cleanly.
//
// The standalone command (cmd/skywire-visor/commands) calls it with
// context.Background().
func Run(parentCtx context.Context, conf *visorconfig.V1, opts Options) error {
	return run(parentCtx, conf, opts)
}

// preflightSingleInstance refuses to start when another visor is already
// serving on this visor's configured local RPC address (cli_addr). Without it,
// a second visor races the first for the transport UDP socket and the
// hypervisor HTTP port and dies deep in init with an opaque bind error; here we
// detect it up front and say exactly what is already running. A second visor
// on the host is configured with its own cli_addr, which this check passes.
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

// run is the implementation for both the standalone cobra entry point
// and the multi-service supervisor. parentCtx is the parent of the
// SignalContext built around it. Each Reload ends the running visor and
// starts the next one here, in the same call.
func run(parentCtx context.Context, conf *visorconfig.V1, opts Options) error {
	// The runtime-log hook JSON-encodes every entry it accepts under a
	// process-wide mutex, so it captures info and above by default rather than
	// every level (see logstore.DefaultHookLevel). log_hook_level puts debug
	// back in the buffer for a debugging session.
	store, hook := logstore.MakeStoreLevel(runtimeLogMaxEntries, logging.HookLevel(conf.LogHookLevel, logstore.DefaultHookLevel))
	mLog.AddHook(hook)

	// logBroadcaster fans out logrus entries to gRPC StreamAppLogs
	// subscribers. Attached to both the package-default mLog and the
	// config's MasterLogger so PackageLogger entries from anywhere in
	// the visor end up visible.
	logBroadcaster := logging.NewBroadcaster()
	mLog.AddHook(logBroadcaster)

	opts.reloadConfigs = make(chan *visorconfig.V1, 1)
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

// runUntilReload runs one visor until parentCtx ends, a signal arrives or
// Reload hands it the next config, which it returns once this visor and
// everything this call started are shut down.
func runUntilReload(parentCtx context.Context, conf *visorconfig.V1, opts Options, store logstore.Store, hook logging.Hook, logBroadcaster *logging.Broadcaster) (*visorconfig.V1, error) {
	runCtx, runCancel := context.WithCancel(parentCtx)
	defer runCancel()

	gcmon.Configure(conf.GCTraceSamples)
	gcmon.Default()
	stopPProf := dmsgcmdutil.InitPProf(mLog.PackageLogger("pprof"), opts.PprofMode, opts.PprofAddr)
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

	// hypervisor.wasm_serve: serve the standalone wasm-visor PWA / testing
	// harness from this same visor process, so the operator's rebuild-restart
	// loop re-embeds + re-serves the latest wasm on every restart (no separate
	// `hv serve` process). Off unless configured. Best-effort — a serve error
	// is logged, not fatal.
	// wasmVisor is the visor wasm_serve refreshes its module through, once it is up.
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
				// Without this ServeWasm falls back to a standalone package
				// logger whose output never reaches the visor's log file, so
				// everything it reports — including the stale-command-module
				// warning added in #4845 — was invisible in ./local/log.
				Log: mLog.PackageLogger("wasm-serve"),
			}); err != nil {
				mLog.WithError(err).Error("wasm-serve failed")
			}
		}()
	}

	// Open the service-self uptime recorder before NewVisor so a panic
	// during subsystem init still leaves a session row with the
	// running binary's version. Failure to open is non-fatal — the
	// visor brings up without it; only the /uptime/* surface is missing.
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
	// logBroadcaster + logstore are now installed inside NewVisor (before module
	// init) so the --verbose stream and `cli visor log` work during startup; no
	// post-init wiring needed here.
	if opts.LaunchBrowser {
		if conf.Hypervisor == nil {
			mLog.Errorln("Hypervisor not started - hypervisor UI unavailable")
		} else {
			runBrowser(conf.Hypervisor.HTTPAddr, conf.Hypervisor.EnableTLS)
		}
	}
	<-ctx.Done()
	if err := vis.Close(); err != nil {
		mLog.WithError(err).Error("Visor closed with error.")
	}
	return nextConf.Load(), nil
}

// NewVisor constructs new Visor. logBcast (the master-logger Broadcaster hook)
// and logStore (the in-memory runtime-log ring) are created and attached to the
// loggers by the caller; both are installed on the Visor BEFORE module init so
// the RPC log surfaces (--verbose stream + RuntimeLogs/RuntimeLogsSince) work
// while the visor is still starting up — the RPC binds during module init, so
// wiring these afterward left a window where a log query hit a nil field and
// segfaulted the process. Both may be nil (e.g. tests); all readers nil-guard.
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
		// Always present so any servicedisc client built during init can be
		// handed it, whatever order the modules run in; it stays inert until
		// initSDRegCXO attaches a publisher.
		sdEntryMirror: newSDEntryMirror(),
	}
	v.ptyWhitelist = newPtyWhitelist(conf, v.peerWhitelist)
	v.watchSkyenv()
	v.isServicesHealthy.init()
	v.isUptimeTrackerHealthy.init()
	v.isAutoconnectHealthy.init()
	v.isTransportabilityHealthy.init()

	// An absent log_level means "unconfigured", so fall back to the SAME
	// default config generation uses — skyenv.LogLevel ("info"), documented
	// there as "the default log level of the visor". This used to fall back to
	// "debug", so any config that reached the visor without the field ran at
	// debug forever while every other layer said the default was info.
	//
	// It bites hardest in the browser: measured on the wasm desk, the visor
	// emitted 11.6 log lines/sec of which 75% were DEBUG — string formatting
	// and allocation nobody reads, on a single-threaded runtime where the Go
	// heap's peak is never returned to the host. The wasm config writer
	// (pkg/skywireconfig/genvisor/marshal_js.go) writes LogLevel verbatim with
	// no default of its own, which is one way to arrive here empty.
	//
	// The --loglvl flag (opts.LogLevel, validated in run) wins over the
	// config but is never stored in it: a later Flush would write it to disk,
	// and the config would keep it after the flag was gone.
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
	// Install the log broadcaster AND logstore BEFORE the modules init below
	// (the gRPC/RPC "cli" module among them) so log queries that arrive during
	// startup — a `cli ... --verbose` stream, or `cli visor log[ --follow]`
	// hitting RuntimeLogs/RuntimeLogsSince — find these wired instead of racing
	// the post-NewVisor setters and either getting "log broadcaster not
	// available" or segfaulting on a nil logstore. The hooks were attached to
	// the loggers by the caller, so entries are already being captured.
	v.forwardAccess = accesslog.New(v.conf.MasterLogger().PackageLogger(accesslog.Module))
	v.logBcast = logBcast
	v.logstore = logStore
	v.services = NewServiceRegistry()
	v.services.SetSelfDialFallback(v.selfDialForwarded)
	// Constructed eagerly rather than as an init module: the hub has no
	// dependencies and locks internally, and building it here removes any
	// window where an app publishing early finds a nil hub.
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
		// dmsg.Client.serve() reads ctx.Value("dmsgServer") (string key)
		// to pin discovery to a single server PK. Match that key exactly
		// — a private struct type here would silently disable pinning.
		ctx = context.WithValue(ctx, "dmsgServer", opts.DmsgServer) //nolint:staticcheck // SA1029: matches dmsg.Client's existing string key
		if opts.DmsgServerAddr != "" {
			// --dmsg-server pk@host:port form. dmsg.Client.serve() reads
			// "dmsgServerAddr" alongside "dmsgServer" and skips discovery
			// when both are set, dialing host:port directly.
			ctx = context.WithValue(ctx, "dmsgServerAddr", opts.DmsgServerAddr) //nolint:staticcheck // SA1029: matches dmsg.Client's existing string key
		}
	}
	// Wrap the fully value-decorated ctx in a cancelable child stored on
	// the visor, so Suspend can cancel every network module's context
	// without touching the process-level signal ctx. Resume rebuilds it.
	v.networkCtx, v.networkCancel = context.WithCancel(ctx)
	ctx = v.networkCtx
	// Publish this visor to the apps that will run inside its process, BEFORE
	// module init starts them: the launcher autostarts internal apps during
	// init, and one that looked for the in-process API a moment too early
	// would fall back to dialing cli_addr for the rest of its life. Individual
	// API methods nil-guard the subsystems they read, so being reachable
	// before those exist answers "not ready" rather than crashing.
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
		// Always run the close stack so handlers registered before the
		// failure (dmsg client Serve goroutine, listeners, etc.) get a
		// chance to exit cleanly — otherwise partial init leaks them
		// until the process dies.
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

// isStunReady reports whether there is a STUN verdict to READ — the channel
// being closed AND a client behind it.
//
// The channel alone is not enough, and the one caller dereferences
// v.stun.client the moment this returns true. A browser visor closes
// stun.ready without ever probing (STUN is UDP, initStunClient returns early
// under GOOS=js) precisely so nothing waits forever on a verdict that is not
// coming — which left the channel closed and the client nil, and crashed the
// hypervisor's tpviz refresh loop on every pass:
//
//	panic: runtime error: invalid memory address or nil pointer dereference
//	  pkg/visor.(*Visor).Overview  api_visor.go:50
//	  pkg/tpviz.(*Server).refreshVisorData
//
// "Ready" has to mean readable, or the signal is a trap for its own consumer.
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

// runBrowser opens the hypervisor interface in the browser
func runBrowser(httpAddr string, enableTLS bool) {
	log := mLog.PackageLogger("visor:launch-browser")

	addr := httpAddr
	if addr[0] == ':' {
		addr = "localhost" + addr
	}
	if addr[:4] != "http" {
		if enableTLS {
			addr = "https://" + addr
		} else {
			addr = "http://" + addr
		}
	}
	go func() {
		if !isHvRunning(addr, 5) {
			log.Error("Cannot open hypervisor in browser: status check failed")
			return
		}
		if err := webbrowser.Open(addr); err != nil {
			log.WithError(err).Error("webbrowser.Open failed")
		}
	}()
}

func isHvRunning(addr string, retries int) bool {
	url := addr + "/api/ping"
	for range retries {
		time.Sleep(500 * time.Millisecond)
		resp, err := http.Get(url) // nolint: gosec
		if err != nil {
			continue
		}
		err = resp.Body.Close()
		if err != nil {
			continue
		}
		if resp.StatusCode < 400 {
			return true
		}
	}
	return false
}

// Close safely stops spawned Apps and Visor.
func (v *Visor) Close() error {
	if v == nil {
		return nil
	}
	// todo: with timout: wait for the module to initialize,
	// then try to stop it
	// don't need waitgroups this way because modules are concurrent anyway
	// start what you need in a module's goroutine?
	//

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

	// Snapshot the close stack under initLock before iterating. Suspend/Resume
	// mutate v.closeStack concurrently (Suspend replaces it with the kept set,
	// Resume's re-init appends closers via pushCloseStack), so reading
	// v.closeStack[i] against a recomputed len(v.closeStack) races and panics
	// "index out of range" when the slice shrinks mid-loop (e.g. a shutdown
	// signal arriving during a Suspend). Copy under the lock, then run the
	// copied closers unlocked — their fns take time / may take the lock. Same
	// snapshot pattern Suspend itself uses.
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

// SetLogBroadcaster wires the visor with the master logger's
// Broadcaster hook. Stored on the Visor so the gRPC adapter can
// forward Subscribe calls through to it.
func (v *Visor) SetLogBroadcaster(b *logging.Broadcaster) {
	v.logBcast = b
}

// SubscribeLogs subscribes to log entries matching the filter.
// Wraps the broadcaster so callers don't need a direct handle.
// Returns nil channel + nil cancel when the broadcaster is not
// installed (e.g. tests).
func (v *Visor) SubscribeLogs(f logging.Filter, capacity int) (<-chan *logging.Entry, func() uint64) {
	if v.logBcast == nil {
		return nil, func() uint64 { return 0 }
	}
	return v.logBcast.Subscribe(f, capacity)
}

// RecentAppEvents returns the recent app-scoped route/transport events and log
// lines captured for appName by the log broadcaster's per-app ring, filtered to
// entries at least as severe as minLevel. Both slices are oldest-first. Returns
// empty slices (not an error) when nothing has been captured.
func (v *Visor) RecentAppEvents(appName string, minLevel logging.Level) (events, logs []logging.Record) {
	if v.logBcast == nil {
		return nil, nil
	}
	return v.logBcast.RecentByApp(appName, minLevel)
}

// RecentAppLogMerged returns the recent events+logs for appName merged into one
// time-ordered slice (oldest first), filtered to entries at least as severe as
// minLevel. This is the "reading the log" view `cli proxy log` prints.
func (v *Visor) RecentAppLogMerged(appName string, minLevel logging.Level) []logging.Record {
	if v.logBcast == nil {
		return nil
	}
	return v.logBcast.RecentMerged(appName, minLevel)
}

// SubscribeGroupMessages registers a live subscriber on the visor's
// group inbox. Every message delivered to the inbox from this point
// forward is fanned out to the returned channel (bounded; bursts past
// capacity are dropped and counted via the cancel-returned uint64).
//
// Powers the gRPC StreamGroupMessages handler — the long-lived
// streaming replacement for the net/rpc GroupPoll loop. Backlog
// (messages already buffered in the ring at subscribe time) is NOT
// replayed by this method; callers that want that should call
// SnapshotGroupMessagesAfter alongside Subscribe (the streaming
// handler does exactly that to replay missed events on reconnect).
//
// Returns nil channel + a no-op cancel when grouping is disabled on
// this visor (e.g. early init or tests).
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

// SnapshotGroupMessagesAfter returns the ring-buffered group inbox
// snapshot of messages with TS > since. Used by the gRPC streaming
// handler to replay events that landed during a client's reconnect
// window — the CLI tracks the last-seen timestamp and the server
// drains anything newer from the buffer before entering the live
// dispatch loop. Returns nil when grouping is disabled.
//
// Filter contract: strict greater-than (TS > since). The streaming
// handler's lastSentNs dedup assumes this — a >= filter would
// quietly reintroduce duplicate cursor-message delivery. Do not
// relax to >= without auditing every caller.
//
// Buffer size bounds the replay depth; see groupInboxCap. A client
// that's been disconnected longer than the buffer turnover will see
// only the most recent groupInboxCap messages, not the full gap.
// Same limitation as PairPoll/snapshotAfter.
func (v *Visor) SnapshotGroupMessagesAfter(since time.Time) []visorapi.GroupMessage {
	v.initLock.RLock()
	inbox := v.grouping.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return nil
	}
	return inbox.snapshotAfter(since)
}

// SnapshotGroupHistoryAfter returns persisted group messages with
// TS > since from the durable history sink (if configured). Powers
// the gRPC streaming handler's history-fallback path: when a
// subscriber's reconnect gap is longer than the in-memory inbox
// ring (groupInboxCap = 256 messages) can cover, the handler falls
// through to this method to backfill from bbolt. The two sources
// are merged + dedup'd at the handler layer.
//
// Returns nil + nil error when no history sink is configured
// (operator hasn't set GroupHistoryDB), an unknown group, or no
// messages newer than `since`. nil-vs-empty is not distinguished;
// callers treat both as "no history backfill available, stick with
// inbox-only".
//
// Filter contract matches SnapshotGroupMessagesAfter: strict
// greater-than (TS > since). The handler's lastSentNs dedup
// depends on it.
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

// FetchAllTransportEntries pulls every transport from the configured TPD
// client AND merges in the local transport manager's view. The TPD bulk
// endpoint can lag behind reality (its cache is async-refreshed), so a
// transport this visor has actively negotiated may not be present yet.
// The local transport manager is authoritative for "what this visor can
// actually dial right now"; merging avoids missed 1-hop routes in calc
// responses while the BFS depth limit + streaming output bound memory.
//
// Dedup is by transport ID — TPD's view is preferred when it has a
// matching entry (it carries label/QoS metadata the local view lacks).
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

	// Capture unhandled panics / fatal runtime errors to disk. The Go runtime
	// writes these straight to stderr (the terminal) and NOT through logrus, so a
	// crash otherwise leaves nothing in skywire.log — worst of all a panic on a
	// background goroutine, which a top-level recover() can neither catch nor even
	// stack-trace correctly (by the time a deferred recover runs the stack has
	// unwound). SetCrashOutput (Go 1.23+) mirrors the FULL original traceback of
	// any unrecovered panic/fatal error to skywire-crash.log, in ADDITION to
	// stderr — so the terminal still shows it live and it survives the run for
	// postmortem. A crash left there by a previous run is surfaced in skywire.log
	// on the next boot so it isn't missed.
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

	hook := newTextLogHook(logFile)
	mLog.Hooks.Add(hook)
	conf.MasterLogger().Hooks.Add(hook)

	if logJSON {
		addJSONLogHook(conf)
	}
}

// addJSONLogHook mirrors every log entry to <local_path>/log/skywire.jsonl as
// one JSON object per line, IN ADDITION to the human-readable skywire.log.
//
// The text log is the right thing to read; it is the wrong thing to query.
// Answering "what did wasm-serve report during this boot" means grepping a
// format that was never meant to be parsed, and the fields the logger was given —
// module, error, and whatever WithField carried — are flattened into the
// message on the way out. The JSON lines keep them, so the same question is
// `jq 'select(.module=="wasm-serve")' skywire.jsonl` with no regex at all.
//
// Opt-in (--log-json) because it doubles the write volume. Prefer `cli visor
// state` for anything that is CURRENT state; this is for transient events —
// boot ordering, a crash sequence, what happened before a restart — which a
// snapshot cannot express.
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

// GetTransportTypeCounts returns a count of live transports keyed by their
// actual network type (excluding "user" labeled). The key set is derived from
// the transports present rather than a hardcoded subset, so every current and
// future transport type (stcpr, sudph, stcp, dmsg, squicr, swsr, swtr, webrtc,
// …) is represented.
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

// GetTransportCounts returns the count of STCPR and SUDPH transports (excluding
// "user" labeled). Retained for backward compatibility; GetTransportTypeCounts
// reports every live transport type.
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

// newTextLogHook builds the file hook for the human-readable log at path.
//
// One writer, deliberately. This once had a lumberjack.Logger per level, all
// over this same file. Rotation is per writer, so whichever level first
// crossed MaxSize renamed the file while the others kept writing to the
// renamed, then reaped, inode, and the INFO, WARN and ERROR lines were lost.
// One writer keeps every level on a single rotating file.
func newTextLogHook(path string) logging.Hook {
	return logging.NewFormatterHook(&lumberjack.Logger{
		Filename:   path,
		MaxSize:    1,
		MaxBackups: 1,
		MaxAge:     1,
	}, logging.TraceLevel, &logging.TextFormatter{
		DisableColors:   true,
		FullTimestamp:   true,
		ForceFormatting: true,
	})
}
