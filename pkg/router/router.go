// Package router pkg/router/router.go c2-net-routing
package router

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
)

//go:generate mockery --name Router --case underscore --inpackage

const (
	// DefaultRouteKeepAlive is how long an idle route lasts. Data transfer refreshes it, and it
	// is short so idle routes do not fill the routing table.
	DefaultRouteKeepAlive = 10 * time.Minute
	// DefaultRulesGCInterval is the default duration for garbage collection of routing rules.
	DefaultRulesGCInterval = 10 * time.Second
	acceptSize             = 1024
	// acceptConcurrency is how many accepted setups may await a handshake at once.
	acceptConcurrency = 64

	// handshakeAwaitTimeout bounds the wait for the peer's handshake. A dead hop burns it
	// all, yet loaded ARM exits and wasm visors need more than 6s.
	handshakeAwaitTimeout = 10 * time.Second

	// routeSetupDialTimeout bounds one setup attempt, or a setup RPC that never replies leaves
	// the app stuck in "starting" even with --reconnect.
	routeSetupDialTimeout = 30 * time.Second

	// routeSetupAttemptFloor is the least time one setup attempt gets (setupAttemptTimeout).
	// A healthy cascade takes 2-5 s.
	routeSetupAttemptFloor = 8 * time.Second

	maxHops       = 1000
	retryDuration = 2 * time.Second
	retryInterval = 500 * time.Millisecond
)

// handshakeRetransmitInterval resends the setup handshake while waiting, since it is one
// packet with no ARQ. 0 disables resending.
var handshakeRetransmitInterval = 1 * time.Second

var (
	// ErrUnknownPacketType is returned when packet type is unknown.
	ErrUnknownPacketType = errors.New("unknown packet type")

	// ErrRemoteEmptyPK occurs when the specified remote public key is empty.
	ErrRemoteEmptyPK = errors.New("empty remote public key")

	// ErrDialPolicyDropped is returned when the DialHook's BeforeDial returns Fallback="drop",
	// meaning routing policy refused the dial.
	ErrDialPolicyDropped = errors.New("dial refused by routing policy")

	// ErrNoTransportFound is returned when not even one transport is found.
	ErrNoTransportFound = errors.New("no transport found")
)

// RouteSetupHook sets up a transport to the remote: reuse one, else stcpr or sudph, else
// other direct types in preference order, dmsg last.
type RouteSetupHook func(cipher.PubKey, *transport.Manager) error

// Config configures Router.
type Config struct {
	Logger           *logging.Logger
	MasterLogger     *logging.MasterLogger
	PubKey           cipher.PubKey
	SecKey           cipher.SecKey
	TransportManager *transport.Manager
	RouteFinder      rfclient.Client
	// PreferLocalRouteTo, when true for dst, tries local route calculation before the route
	// finder. A hypervisor sets it for its attached visors.
	PreferLocalRouteTo func(dst cipher.PubKey) bool
	RouteGroupDialer   RouteGroupDialer
	SetupNodes         []cipher.PubKey
	RulesGCInterval    time.Duration
	MinHops            uint16
	MaxHops            uint16
	// ExcludeTransportTypes drops routes using any of these lowercased types
	// (visorconfig.Routing.RouteExcludeTransportTypes).
	ExcludeTransportTypes []string
	// NoTransit refuses being an intermediate hop (visorconfig.Routing.NoTransit). Routes that
	// start or end here are unaffected.
	NoTransit bool
	// DisableRaceRouteSetup makes DialRoutes create the direct transport before routing,
	// instead of racing it against existing transports (the default).
	DisableRaceRouteSetup bool
	// ParallelRouteSetup is how many top-K candidates race per dial, first handshake wins.
	// 1 is sequential, 0 means default, clamped to maxParallelRouteSetup.
	ParallelRouteSetup int
	// AwaitSetupListener, if set, is used for DmsgAwaitSetupPort, so the port can be reserved
	// early and early dials do not fail with no listener.
	AwaitSetupListener *dmsg.Listener
	// AppLookup resolves a port to an app name, to tag log entries with app_name. nil leaves
	// them untagged.
	AppLookup func(routing.Port) (string, bool)

	// DialHook, if set, lets routing policy adjust per-dial knobs or refuse the dial
	// (dial_hook.go, pkg/router/policy/). nil costs nothing.
	DialHook DialHook

	// PolicyOnControlPorts opts control-plane ports back into routing policy, which by default
	// they bypass because it destabilizes their handshakes.
	PolicyOnControlPorts bool

	// MuxFEC advertises CapFEC on mux route groups so repair frames are
	// striped alongside data (off by default; see visorconfig Routing.MuxFEC).
	MuxFEC bool

	// ExcludeSameLANHops drops same-LAN peers as intermediates, since they add no path
	// diversity. They stay usable as destinations.
	ExcludeSameLANHops bool
	// SelfPublicIP returns the STUN public IP or nil, used by ExcludeSameLANHops to catch the
	// NAT-hairpin case.
	SelfPublicIP func() net.IP
}

// SetDefaults sets default values for certain empty values.
func (c *Config) SetDefaults() {
	if c.Logger == nil {
		c.Logger = logging.MustGetLogger("router")
	}

	if c.RouteGroupDialer == nil {
		c.RouteGroupDialer = NewSetupNodeDialer()
	}

	if c.RulesGCInterval <= 0 {
		c.RulesGCInterval = DefaultRulesGCInterval
	}

	if c.MaxHops == 0 {
		c.MaxHops = maxHops
	}

	// 0 (unset) => race the default number of candidates. An operator who
	// wants the legacy strictly-sequential setup sets this to 1 explicitly.
	if c.ParallelRouteSetup == 0 {
		c.ParallelRouteSetup = defaultParallelRouteSetup
	}
	if c.ParallelRouteSetup > maxParallelRouteSetup {
		c.ParallelRouteSetup = maxParallelRouteSetup
	}
}

// DialOptions describes dial options.
type DialOptions struct {
	MinForwardRts         int
	MaxForwardRts         int
	MinConsumeRts         int
	MaxConsumeRts         int
	Retries               int
	UseExistingTpOnly     bool          // If true, only use routes through existing transports, don't create new ones
	EnsureDirectTransport bool          // If true, create a direct transport to the destination if none exists, then dial direct-only (the `--direct` foot-gun fix). Implies a 1-hop, route-finder-bypassing dial that self-heals when the transport drops.
	TransportID           uuid.UUID     // If set, use this specific transport (skips route calculation for direct transports)
	ForwardHops           []routing.Hop // If set, use these hops for forward path (skips route calculation)
	ReverseHops           []routing.Hop // If set, use these hops for reverse path (skips route calculation)
	MuxRoutes             int           // Number of parallel routes to establish (0 or 1 = single route, >1 = mux)
	ExcludeTransportIDs   []uuid.UUID   // Transport IDs to exclude from route calculation (for mux)
	// ExcludeRemoteTransportIDs are transports the reverse path must not leave the destination
	// over, since it refuses a second leg on one already in the group (#3954).
	ExcludeRemoteTransportIDs []uuid.UUID
	// ExcludeFirstHopPeers and IPs exclude a sibling tunnel's whole first-hop peer, since its
	// other transports share the same link. Soft preference.
	ExcludeFirstHopPeers []cipher.PubKey
	ExcludeFirstHopIPs   []string
	// Datagram asks for a faithful-UDP DatagramRouteGroup beside the reliable one (#2607). The
	// peer must also call RegisterDatagramPort.
	Datagram bool
	// MinHops overrides Config.MinHops for this dial when > 0. >= 2 also suppresses the direct
	// transport shortcut. 0 inherits.
	MinHops int
	// ExcludeIntermediatePKs are intermediates paths must not use (endpoints exempt). The mux
	// loop fills it so routes are disjoint.
	ExcludeIntermediatePKs []cipher.PubKey
	ExcludeDMSG            bool // Exclude DMSG transports (for mux — DMSG is a relay, not suitable for multiplexing)
	// DiversifyTransports excludes first hops of sibling groups to the same dst so throughput
	// sums (docs/mux_aggregation_rfc.md step 3). Falls back to shared.
	DiversifyTransports bool
	// RequireDisjointFirstHop fails with ErrNoDisjointFirstHop instead of sharing a first hop,
	// so a pool knows to stop. Needs DiversifyTransports.
	RequireDisjointFirstHop bool
	// TunnelRole is the dialer's "active" or "standby" label (MuxInfo.TunnelRole), empty
	// elsewhere and on the accepting end.
	TunnelRole string
	// AdoptReservePort turns the dial into adopting the split reserve with that far-end port
	// (leg_adopt.go). It fails if none answers. 0 is an ordinary dial.
	AdoptReservePort routing.Port
	// LocalOnly takes only the 0-hop direct path, over a transport to a peer
	// on this visor's local network, made on demand. It never sets up a route.
	LocalOnly bool
	// dialNotes is DialRoutes' decision trail, recorded by finishDial as MuxEventDialDecision
	// for `visor state`.
	dialNotes []string
	// Distribution overrides the per-packet distribution when Mode is not DistributionUnset,
	// set by policy or a CLI caller. Zero uses the visor default.
	Distribution DistributionConfig
	KeepAlive    time.Duration // Route keepalive (0 = DefaultRouteKeepAlive). Routes idle longer expire.
	// ParallelRouteSetup overrides Config.ParallelRouteSetup for this dial. 1 is sequential,
	// 0 inherits.
	ParallelRouteSetup int
	// AppName is the dialing app, set via appnet.WithAppName. scopedLog prefers it, since the
	// source port is ephemeral.
	AppName string

	// ForwardMinHops and ReverseMinHops override MinHops for one direction when > 0, e.g. a
	// direct uplink with multihop download.
	ForwardMinHops int
	ReverseMinHops int

	// ForwardMuxRoutes and ReverseMuxRoutes override MuxRoutes per direction. 0 inherits, so set
	// 1 for exactly one route.
	ForwardMuxRoutes int
	ReverseMuxRoutes int

	// RotationIntervalSeconds > 0 runs the rotation hook every N seconds to drop or add legs,
	// from RouteSpec.RotationIntervalSeconds.
	RotationIntervalSeconds int
}

// DefaultDialOptions returns default dial options.
// Used by default if nil is passed as options.
func DefaultDialOptions() *DialOptions {
	return &DialOptions{
		MinForwardRts: 1,
		MaxForwardRts: 1,
		MinConsumeRts: 1,
		MaxConsumeRts: 1,
		Retries:       3,
	}
}

// EffectiveMinHops returns the per-direction min-hops, the override or else MinHops.
// 0 means inherit Config.MinHops.
func (o *DialOptions) EffectiveMinHops(forward bool) int {
	if o == nil {
		return 0
	}
	if forward {
		if o.ForwardMinHops > 0 {
			return o.ForwardMinHops
		}
	} else {
		if o.ReverseMinHops > 0 {
			return o.ReverseMinHops
		}
	}
	return o.MinHops
}

// EffectiveMuxRoutes returns the per-direction route count, the override or else MuxRoutes.
// 0 means a single route.
func (o *DialOptions) EffectiveMuxRoutes(forward bool) int {
	if o == nil {
		return 0
	}
	// A --direct dial is a 1-hop control route, so force a single route whatever policy says.
	if o.EnsureDirectTransport {
		return 1
	}
	if forward {
		if o.ForwardMuxRoutes > 0 {
			return o.ForwardMuxRoutes
		}
	} else {
		if o.ReverseMuxRoutes > 0 {
			return o.ReverseMuxRoutes
		}
	}
	return o.MuxRoutes
}

// AnyMinHopsConstraint reports whether any min-hops is set, which suppresses the downgrade
// to 1 when a direct transport exists.
func (o *DialOptions) AnyMinHopsConstraint() bool {
	if o == nil {
		return false
	}
	return o.MinHops > 1 || o.ForwardMinHops > 1 || o.ReverseMinHops > 1
}

// Router is responsible for creating and keeping track of routes.
// Internally, it uses the routing table, route finder client and setup client.
type Router interface {
	io.Closer

	// DialRoutes dials rPK from lPort to rPort, finding and setting up routes and returning a
	// RouteGroup. nil opts means all 1.
	DialRoutes(ctx context.Context, rPK cipher.PubKey, lPort, rPort routing.Port, opts *DialOptions) (net.Conn, error)
	PingRoute(ctx context.Context, rPK cipher.PubKey, lPort, rPort routing.Port, opts *DialOptions) (net.Conn, error)

	// DialRoutesDatagram dials a faithful-UDP route (#2607). Keep the reliable conn open, since
	// closing it kills the sibling. Errors without peer datagram intent.
	DialRoutesDatagram(ctx context.Context, rPK cipher.PubKey, lPort, rPort routing.Port, opts *DialOptions) (net.Conn, *DatagramRouteGroup, error)

	// RegisterDatagramPort and UnregisterDatagramPort mark a local port for faithful UDP
	// (#2607). Only registered ports get an accept-side sibling.
	RegisterDatagramPort(port routing.Port)
	UnregisterDatagramPort(port routing.Port)

	// AcceptDatagram blocks for an accept-side datagram sibling and its local port. The
	// forwarded_ports.udp server loop drains it.
	AcceptDatagram(ctx context.Context) (*DatagramRouteGroup, routing.Port, error)

	// AcceptRoutes blocks for a setup node AddRules, saves the rules and returns the
	// RoutingGroup.
	AcceptRoutes(context.Context) (net.Conn, error)
	SaveRoutingRules(rules ...routing.Rule) error
	ReserveKeys(n int) ([]routing.RouteID, error)
	IntroduceRules(rules routing.EdgeRules) error
	Serve(context.Context) error
	SetupIsTrusted(cipher.PubKey) bool
	SetMinHop(uint16)

	// EffectiveMinHops resolves per-dial and global min-hops, so callers bypassing route setup
	// (appnet's direct dial) can honor it.
	EffectiveMinHops(opts *DialOptions) uint16
	SetExistingTPOnly(bool)
	SetForceLocalRoutes(bool)
	// SetDstTransportOracle wires the destination-transport oracle for RSN-oracle 2-hop routes
	// (rsn_oracle_routes.go). nil disables it.
	SetDstTransportOracle(DstTransportOracle)
	SetMuxMode(WeightMode)
	// SetMuxFEC / GetMuxFEC mirror Config.MuxFEC at runtime; the setting is
	// read when a mux route group is BUILT, so it reaches new groups only.
	SetMuxFEC(bool)
	GetMuxFEC() bool
	GetExistingTPOnly() bool
	GetForceLocalRoutes() bool
	GetLastRouteCalcTime() time.Duration
	ActiveRouteStatuses() []RouteStatus
	RoutingTableStats() routing.RoutingTableStats
	AddMuxRouteByHops(desc routing.RouteDescriptor, fwd, rev []routing.Hop) error
	GrowMuxRoute(desc routing.RouteDescriptor, target, minHops int) (int, error)
	// GrowMuxFromPool adds up to legs mux legs from the app's standby tunnels, else via
	// GrowMuxRoute's finder (pool_legs.go).
	GrowMuxFromPool(localPort routing.Port, legs, minHops int) (int, error)
	RemoveMuxRouteByTransport(desc routing.RouteDescriptor, tpID uuid.UUID) error

	// SetMuxDirectionForApp pins direction on every active directional group of the app,
	// returning the count. Errors if none.
	SetMuxDirectionForApp(appName string, mode byte) (int, error)

	// RouteGroupHops returns the forward hops of the group matching desc or its inversion, or
	// nil.
	RouteGroupHops(desc routing.RouteDescriptor) []RouteHopInfo

	// DialHook returns the routing-policy hook or nil, so non-router dials like VStreamMux can
	// use it with ctx.is_direct_dial=true.
	DialHook() DialHook

	// RouteGroupMuxInfo returns per-leg mux state for the group matching desc or its inversion,
	// false if none.
	RouteGroupMuxInfo(desc routing.RouteDescriptor) (MuxInfo, bool)

	// RouteGroupMuxInfoForApp returns mux snapshots for every active group of the named app,
	// empty if none.
	RouteGroupMuxInfoForApp(appName string) []MuxInfo

	// RouteGroupMuxInfoAll returns mux snapshots for every active route group, for
	// `cli visor state`.
	RouteGroupMuxInfoAll() []MuxInfo

	// CloseRouteGroupsForApp closes all of an app's groups when it stops, so they are not kept
	// alive, and returns the count.
	CloseRouteGroupsForApp(appName string) int

	// MuxEvents returns the bounded history of group and leg changes with reasons. It outlasts
	// the visor log ring.
	MuxEvents() []MuxEvent

	// MuxCounters returns router-wide cumulative counters, which survive the MuxEvents ring
	// wrapping.
	MuxCounters() MuxCounters

	// NoteTunnelEvent records an app's tunnel decision on the group dialed from localPort,
	// setting TunnelRole if role is set. False if not found.
	NoteTunnelEvent(localPort routing.Port, event, reason, role string) bool

	// Routing table related methods
	RoutesCount() int
	Rules() []routing.Rule
	Rule(routing.RouteID) (routing.Rule, error)
	SaveRule(routing.Rule) error
	DelRules([]routing.RouteID)
}

// router implements visor.PacketRouter, managing the routing table via setup nodes,
// forwarding packets and managing route groups.
type router struct {
	mx               sync.Mutex
	setupNodesMx     sync.Mutex // guards conf.SetupNodes, whose order dials change
	conf             *Config
	logger           *logging.Logger
	mLogger          *logging.MasterLogger
	sl               *dmsg.Listener
	dmsgC            *dmsg.Client
	trustedVisors    map[cipher.PubKey]struct{}
	tm               *transport.Manager
	rt               routing.Table
	rgsNs            map[routing.RouteDescriptor]*NoiseRouteGroup    // Noise-wrapped route groups to push incoming reads from transports.
	rgsRaw           map[routing.RouteDescriptor]*RouteGroup         // Not-yet-noise-wrapped route groups. when one of these gets wrapped, it gets removed from here
	rgsDatagrams     map[routing.RouteDescriptor]*DatagramRouteGroup // faithful-UDP (DatagramPacket) route groups, keyed like rgsNs; #2607 stage-4 dispatch
	intake           intakeCounters                                  // inbound-path counters for `visor state` (router_intake.go)
	forward          forwardTable                                    // per-next-hop transit write queues, off the serve loop (router_forward.go)
	muxFEC           atomic.Bool                                     // live mirror of Config.MuxFEC; read when a mux route group is built (settings.go)
	transitPaused    atomic.Bool                                     // refuse transit on top of Config.NoTransit while set (SetTransitPaused)
	muxEvents        muxEventRing                                    // bounded history of route-group/mux-leg changes with reasons (mux_events.go)
	routeSource      routeSourceCounters                             // where routes came from (router_route_source.go)
	datagramPorts    map[routing.Port]struct{}                       // local ports with faithful-UDP intent; the accept side builds a datagram sibling only for these (#2607 on-demand-by-local-intent)
	acceptDatagram   chan datagramAccept                             // accept-side datagram siblings, drained by AcceptDatagram (the forwarded_ports.udp server loop)
	firstHopHolds    dialFirstHopHolds                               // first hops claimed by IN-FLIGHT diversify dials, so concurrent pool fills can't all pick one transport (see dial_first_hop_holds.go, #5125)
	pending          *pendingPackets                                 // frames parked during the rule-save -> route-group-register window (see router_pending.go)
	pendingLegs      *pendingLegs                                    // aux mux legs buffered while their route group is still initializing (see router_pending_legs.go, #80)
	rpcSrv           *rpc.Server
	directSetup      directSetupState // peers that refused a one-hop setup without a setup node (direct_setup.go)
	accept           chan acceptEntry
	accepted         chan acceptResult // handshakes finished off the accept loop
	acceptSem        chan struct{}     // bounds the handshakes awaited at once
	acceptStale      atomic.Uint64     // setups dropped for outliving their initiator
	adopted          chan net.Conn
	done             chan struct{}
	once             sync.Once
	routeSetupHookMu sync.Mutex
	routeSetupHooks  []RouteSetupHook // see RouteSetupHook description
	existingTpOnly   atomic.Bool      // when true, don't create new transports for routing
	// sameLANPeersFn overrides the same-LAN peer source for tests. nil uses
	// Manager.SameLANPeers (#4253).
	sameLANPeersFn   func() []cipher.PubKey
	forceLocalRoutes atomic.Bool // when true, skip route finder and use local route calculation
	// responderBulkSpread (default true) spreads a mux responder's downloads by capacity
	// (router_serve.go), set via SetResponderBulkSpread.
	responderBulkSpread atomic.Bool
	// protects conf.MinHops, which SetMinHop changes at runtime while dials
	// are reading it — see SetMinHop / MinHops.
	minHopsMu         sync.RWMutex
	muxMode           WeightMode        // default weight mode for new mux connections
	lastRouteCalcTime atomic.Int64      // nanoseconds the last local route calculation took
	tpdCache          *tpdSnapshotCache // one-snapshot TTL cache of GetAllTransports, see tpd_cache.go
	localRoutes       *localRouteMemo   // memoized calculateLocalRoutes BFS, keyed on snapshot version + local first-hop set
	suspects          *suspectHopCache  // short-TTL penalty cache for intermediates that lost/failed a setup race (see parallel_route_setup.go)
	deadRoutes        *deadRouteCache   // short-TTL exclusion of whole routes that died young without carrying payload (see dead_route_cache.go)
	warmRoutes        *warmRoutePool    // visor-level shared cache of disjoint aux-leg PLANS to an exit, shared across route groups (see warm_route_pool.go / docs/design/shared-warm-route-pool.md)
	oraclePlans       *oraclePlanCache  // singleflight + claim ledger over the RSN-oracle candidate sets, so N concurrent dials to one exit make ONE query and take N DISTINCT intermediates (see oracle_plan_cache.go)
	// dstTpOracle fetches the destination's own transports via an RSN-signed query
	// (rsn_oracle_routes.go). nil disables it.
	dstTpOracle   DstTransportOracle
	dstTpOracleMu sync.Mutex

	// tpListFetcher reads other visors' signed transport lists over transports
	// for 3-hop routes. Set via SetTransportListFetcher.
	tpListFetcher TransportListFetcher
	tpListMu      sync.Mutex
}

// DstTransportOracle fetches a destination's own transport list, for RSN-oracle 2-hop
// routes. The visor implements it. Declared untagged so Router compiles.
type DstTransportOracle interface {
	DstTransports(ctx context.Context, src, dst cipher.PubKey) ([]*transport.Entry, error)
}

// SetDstTransportOracle installs the destination transport oracle. Until then
// fetchBestRoutes uses route-finder and TPD only.
func (r *router) SetDstTransportOracle(o DstTransportOracle) {
	r.dstTpOracleMu.Lock()
	r.dstTpOracle = o
	r.dstTpOracleMu.Unlock()
}

// dstTransportOracle returns the configured oracle (may be nil).
func (r *router) dstTransportOracle() DstTransportOracle {
	r.dstTpOracleMu.Lock()
	defer r.dstTpOracleMu.Unlock()
	return r.dstTpOracle
}

// scopedLog returns a logger tagged with app_name if AppLookup resolves lPort, else the bare
// logger.
func (r *router) scopedLog(lPort routing.Port) *logging.Logger {
	if r.conf == nil || r.conf.AppLookup == nil {
		return r.logger
	}
	name, ok := r.conf.AppLookup(lPort)
	if !ok || name == "" {
		return r.logger
	}
	return r.logger.WithAppName(name)
}

// scopedLogForOpts tags with opts.AppName, else falls back to scopedLog. DialRoutes' lPort
// is ephemeral and does not resolve.
func (r *router) scopedLogForOpts(opts *DialOptions, lPort routing.Port) *logging.Logger {
	if opts != nil && opts.AppName != "" {
		return r.logger.WithAppName(opts.AppName)
	}
	return r.scopedLog(lPort)
}

// New constructs a new Router.
func New(dmsgC *dmsg.Client, config *Config, routeSetupHooks []RouteSetupHook) (Router, error) {
	config.SetDefaults()

	sl := config.AwaitSetupListener
	if sl == nil {
		var err error
		sl, err = dmsgC.Listen(skyenv.DmsgAwaitSetupPort)
		if err != nil {
			return nil, err
		}
	}

	trustedVisors := make(map[cipher.PubKey]struct{})
	for _, node := range config.SetupNodes {
		trustedVisors[node] = struct{}{}
	}

	if routeSetupHooks == nil {
		routeSetupHooks = []RouteSetupHook{}
	}

	r := &router{
		conf:            config,
		logger:          config.Logger,
		mLogger:         config.MasterLogger,
		tm:              config.TransportManager,
		rt:              routing.NewTable(config.Logger),
		sl:              sl,
		dmsgC:           dmsgC,
		rgsNs:           make(map[routing.RouteDescriptor]*NoiseRouteGroup),
		rgsRaw:          make(map[routing.RouteDescriptor]*RouteGroup),
		rgsDatagrams:    make(map[routing.RouteDescriptor]*DatagramRouteGroup),
		datagramPorts:   make(map[routing.Port]struct{}),
		acceptDatagram:  make(chan datagramAccept, acceptDatagramBuf),
		pending:         newPendingPackets(),
		pendingLegs:     newPendingLegs(),
		rpcSrv:          rpc.NewServer(),
		accept:          make(chan acceptEntry, acceptSize),
		accepted:        make(chan acceptResult, acceptSize),
		acceptSem:       make(chan struct{}, acceptConcurrency),
		adopted:         make(chan net.Conn, acceptSize),
		done:            make(chan struct{}),
		trustedVisors:   trustedVisors,
		routeSetupHooks: routeSetupHooks,
		tpdCache:        newTPDSnapshotCache(),
		localRoutes:     newLocalRouteMemo(),
		suspects:        newSuspectHopCache(handshakeAwaitTimeout),
		deadRoutes:      newDeadRouteCache(0, 0), // 0 = follow the live route-settings knobs
		warmRoutes:      newWarmRoutePool(0),     // 0 = follow the live route-settings knob
		oraclePlans:     newOraclePlanCache(),
	}
	r.muxFEC.Store(config.MuxFEC)
	// Mux responders default to capacity bulk-spread for downloads (router_serve.go).
	r.responderBulkSpread.Store(true)

	// A transport that closes takes its legs with it, at the close rather than
	// at whatever timeout above happens to notice the silence (transport_close.go).
	if r.tm != nil {
		r.tm.OnTransportClosed(r.closeLegsOnTransport)
	}

	go r.rulesGCLoop()
	go r.poolArbiterLoop()

	gw := NewRPCGateway(r, config.MasterLogger, r.conf.NoTransit)
	gw.transitPaused = &r.transitPaused
	if err := registerRPCGateway(r.rpcSrv, RPCName, gw); err != nil {
		return nil, fmt.Errorf("failed to register RPC server: %w", err)
	}

	return r, nil
}

// RegisterSetupHooks takes variadic RouteSetupHook to add to router's setup functions
// currently not in use
func (r *router) RegisterSetupHooks(rshooks ...RouteSetupHook) {
	r.routeSetupHookMu.Lock()
	r.routeSetupHooks = append(r.routeSetupHooks, rshooks...)
	r.routeSetupHookMu.Unlock()
}

// setupNodesOrdered returns the setup nodes, the one that worked last first.
func (r *router) setupNodesOrdered() []cipher.PubKey {
	r.setupNodesMx.Lock()
	defer r.setupNodesMx.Unlock()
	return slices.Clone(r.conf.SetupNodes)
}

// setupNodePromote puts a setup node that worked at the front.
func (r *router) setupNodePromote(node cipher.PubKey) {
	r.setupNodesMx.Lock()
	defer r.setupNodesMx.Unlock()
	r.conf.SetupNodes = ReorderSetupNodes(slices.Clone(r.conf.SetupNodes), node)
}

// note appends one line to the dial's decision trail (MuxEventDialDecision).
// Nil-safe so call sites need no guard.
func (o *DialOptions) note(format string, args ...any) {
	if o == nil {
		return
	}
	o.dialNotes = append(o.dialNotes, fmt.Sprintf(format, args...))
}

// SetTransitPaused refuses or allows acting as an intermediate hop, on top of
// Config.NoTransit.
func (r *router) SetTransitPaused(p bool) { r.transitPaused.Store(p) }
