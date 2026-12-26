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
	// DefaultRouteKeepAlive is the default expiration interval for routes.
	// Routes are refreshed on every data transfer. This timeout only
	// fires when no data has been sent for this long. Previously 24h,
	// reduced to 10 minutes so idle routes (e.g. from the resolving
	// proxy's one-shot HTTP requests) are cleaned up promptly instead
	// of consuming routing table entries for a full day.
	DefaultRouteKeepAlive = 10 * time.Minute
	// DefaultRulesGCInterval is the default duration for garbage collection of routing rules.
	DefaultRulesGCInterval = 10 * time.Second
	acceptSize             = 1024
	// acceptConcurrency is how many accepted setups may await a handshake at once.
	acceptConcurrency = 64

	// handshakeAwaitTimeout bounds the dial-side wait for the remote's
	// reciprocal route-group handshake. A handshake is a single small packet
	// each way, so even a 3-hop high-latency route completes in ~1-2s
	// (measured: 3-hop loaded p99 RTT ~1.1s). The route-finder ranks
	// candidates by latency, NOT liveness, so a low-latency-but-dead
	// intermediate is picked FIRST and burns this full timeout before the
	// retry-with-exclude loop in DialRoutes can try another candidate — the
	// dominant cost of slow multihop setup (measured 2-hop ~21s / 3-hop ~58s
	// when attempt #1 hit a dead hop, vs ~3s when it hit a live one). 30s was
	// ~20x and 12s ~10x the worst realistic RTT; 6s (~3-5x) keeps a safe
	// margin while making each bad-first attempt cheaper, so more retries fit
	// under the per-route setup-timeout — faster success AND fewer outright
	// timeouts. A genuinely slow-but-alive route that trips this just costs
	// one extra (now cheaper) retry. See DialRoutes.
	// 10s (was 6s): a loaded exit — often a resource-constrained ARM board
	// carrying 1000+ goroutines — can take longer than 6s to return its half of
	// the route-group noise handshake, and a slower initiator (the single-threaded
	// wasm visor) makes that worse; 6s spuriously failed dials to healthy-but-busy
	// exits that a faster peer reaches fine. 10s stays well under the per-route
	// setup budget while tolerating those.
	handshakeAwaitTimeout = 10 * time.Second

	// routeSetupDialTimeout bounds a SINGLE route-group setup attempt
	// (reserve+install via the RouteGroupDialer — the source-driven cascade
	// or the legacy setup-node RPC). Without it, a setup-node / cascade RPC
	// that accepts the request but never replies (a hung dmsg session, an
	// intermediate that churned mid-cascade, or a destination that silently
	// dropped the setup conn) blocks the dial forever. That is the permanent
	// "starting" wedge: the app-side Dial RPC — and the app's own retrier — are
	// blocked inside that one unbounded call, so a transient route drop becomes
	// a permanent stall with no route group, even with --reconnect. Bounding
	// each attempt lets the DialRoutes retry loop advance to a fresh candidate
	// and, on exhaustion, return an error so the app's reconnect loop re-tries.
	// 30s comfortably covers a slow multi-hop cascade (reserve+install ACKs)
	// while staying well under the per-dial ceiling.
	routeSetupDialTimeout = 30 * time.Second

	// routeSetupAttemptFloor is the least one setup attempt is given when
	// the dial's remaining budget is split (see setupAttemptTimeout): a
	// healthy cascade takes 2-5 s, a slow multi-hop one more.
	routeSetupAttemptFloor = 8 * time.Second

	maxHops       = 1000
	retryDuration = 2 * time.Second
	retryInterval = 500 * time.Millisecond
)

// handshakeRetransmitInterval is how often the initiator re-sends its setup
// handshake packet while waiting (up to handshakeAwaitTimeout) for the peer's
// reciprocal handshake. The route-group setup handshake is a single unreliable
// packet over the multi-hop route: unlike data frames it is not carried by the
// mux reorder/SACK machinery (which is not built until the handshake completes),
// so a single lost handshake packet on any hop has no ARQ to recover it and the
// initiator would otherwise block for the entire handshakeAwaitTimeout and drop
// an otherwise-live dial. Retransmitting on this interval recovers a lost
// handshake in ~1s instead of failing at 10s. A slow-but-alive path is
// unaffected: the reciprocal handshake closes handshakeProcessed and stops the
// retransmits. Set to 0 to disable retransmission (legacy single-shot behavior).
var handshakeRetransmitInterval = 1 * time.Second

var (
	// ErrUnknownPacketType is returned when packet type is unknown.
	ErrUnknownPacketType = errors.New("unknown packet type")

	// ErrRemoteEmptyPK occurs when the specified remote public key is empty.
	ErrRemoteEmptyPK = errors.New("empty remote public key")

	// ErrDialPolicyDropped is returned by DialRoutes when the
	// configured DialHook's BeforeDial returns Fallback="drop".
	// Operators see this as the explicit signal that their
	// routing policy refused this dial; it's distinct from any
	// route-finder failure or transport error.
	ErrDialPolicyDropped = errors.New("dial refused by routing policy")

	// ErrNoTransportFound is returned when not even one transport is found.
	ErrNoTransportFound = errors.New("no transport found")
)

// RouteSetupHook is an alias for a function that takes remote public key
// and a reference to transport manager in order to setup i.e:
// 1. If a transport of any type to the remote already exists, continue with route creation over it.
// 2. Otherwise, if the remote advertises stcpr or sudph, establish that transport and continue.
// 3. Otherwise try the remaining direct types in preference order, and a dmsg transport last.
type RouteSetupHook func(cipher.PubKey, *transport.Manager) error

// Config configures Router.
type Config struct {
	Logger           *logging.Logger
	MasterLogger     *logging.MasterLogger
	PubKey           cipher.PubKey
	SecKey           cipher.SecKey
	TransportManager *transport.Manager
	RouteFinder      rfclient.Client
	// PreferLocalRouteTo, when set and true for dst, tries the local route
	// calculation (this visor's transports plus the transport-discovery
	// snapshot, which includes any local graph source) before the route
	// finder is asked. A hypervisor sets it for its attached visors.
	PreferLocalRouteTo func(dst cipher.PubKey) bool
	RouteGroupDialer   RouteGroupDialer
	SetupNodes         []cipher.PubKey
	RulesGCInterval    time.Duration
	MinHops            uint16
	MaxHops            uint16
	// ExcludeTransportTypes hard-excludes routes traversing any of these transport
	// types from the candidate set (see visorconfig.Routing.RouteExcludeTransportTypes).
	// Empty = nothing excluded. Lowercased type names.
	ExcludeTransportTypes []string
	// NoTransit refuses every request to act as an intermediate hop on another
	// visor's route (visorconfig.Routing.NoTransit). Routes that originate or
	// terminate here are unaffected.
	NoTransit bool
	// DisableRaceRouteSetup turns OFF the app-dial race (default: race ON).
	// Normally, when a dial would create a direct transport to the peer
	// (min-hops==1, not existing-tp-only), DialRoutes runs that transport
	// creation in the BACKGROUND and concurrently tries to route over EXISTING
	// transports — returning as soon as either lands, instead of blocking on the
	// (~20s worst-case) transport dial first. Set true to restore the legacy
	// synchronous behavior (create-transport-then-route) as a safety valve.
	DisableRaceRouteSetup bool
	// ParallelRouteSetup is the number of candidate route groups whose
	// reciprocal-handshake setup DialRoutes races CONCURRENTLY per dial
	// attempt (top-K candidates the route-finder returned, ranked by
	// latency/suspect-liveness). The FIRST candidate to complete its
	// handshake WINS and immediately becomes the working route — the dial
	// returns on it without waiting for a "better" one; the losers are
	// canceled and torn down. This collapses establishment from "up to
	// N×handshakeAwaitTimeout" (the old one-candidate-at-a-time retry loop,
	// where every dead / non-forwarding candidate burned the full ~10s
	// handshake await before the next was tried — up to the ~90s dial ceiling,
	// leaving the app wedged in "starting") down to roughly one RTT. A dead-hop
	// candidate simply loses the race instead of blocking the whole dial, so
	// the app converges to a working route (single multihop at min_hops>=2,
	// or direct at min_hops==1) instead of wedging.
	//
	// 1 = strictly-sequential behavior (a clean rollback switch). 0 (unset)
	// is normalized to defaultParallelRouteSetup by SetDefaults; values above
	// maxParallelRouteSetup are clamped. Losing / failed candidates' intermediate
	// hops are marked suspect for a short TTL so the NEXT dial front-loads
	// known-good hops (see suspectHopCache; composes with #4063).
	ParallelRouteSetup int
	// AwaitSetupListener, if non-nil, is used instead of opening a fresh
	// listener on DmsgAwaitSetupPort. This lets callers reserve the port
	// earlier in init (before the transport manager is ready) so peers
	// dialing it during the router-init window don't hit "request has no
	// associated listener" warnings.
	AwaitSetupListener *dmsg.Listener
	// AppLookup, if set, resolves a routing.Port to the originating
	// app name. Used to tag rg-scoped log entries with app_name=<n>
	// so 'cli proxy start --verbose' can scope to a session. nil
	// means no lookup is performed and entries are emitted untagged
	// (the existing behavior).
	AppLookup func(routing.Port) (string, bool)

	// DialHook, when non-nil, is invoked before each DialRoutes
	// to let an operator-supplied routing policy adjust the
	// per-dial knobs (MuxRoutes, MinHops) or refuse the dial
	// entirely. See pkg/router/dial_hook.go for the contract and
	// pkg/router/policy/ for the Starlark-backed implementation
	// the visor wires up when conf.Routing.PolicyPerDial is set.
	//
	// When nil (the default) DialRoutes behaves identically to
	// its pre-integration shape — zero-cost when no policy is
	// configured.
	DialHook DialHook

	// PolicyOnControlPorts opts the routing policy (DialHook) BACK IN for
	// control-plane destination ports (pty, dmsgctrl, setup, hypervisor RPC,
	// …). Default false: those small noise-XK control channels bypass the
	// policy entirely and take a plain base route, because its per-dial
	// evaluation + warm-standby/reshape churn destabilizes their handshakes
	// (the pty 32-leg-mux footgun). Set true to let the operator's policy
	// manage control-plane routes too (advanced; e.g. a policy purpose-built
	// for them). See effectiveDialHook / controlPlanePorts.
	PolicyOnControlPorts bool

	// MuxFEC advertises CapFEC on mux route groups so repair frames are
	// striped alongside data (off by default; see visorconfig Routing.MuxFEC).
	MuxFEC bool

	// ExcludeSameLANHops, when true (the default the visor wires from
	// routing.exclude_same_lan_hops), makes route calculation drop candidate
	// INTERMEDIATE hops that sit on this visor's own local network — a peer
	// reached over a private/RFC1918 endpoint, or (the NAT-hairpin case) a peer
	// reached at this visor's own public IP or its /24. Routing a remote-
	// destination path through a same-LAN peer adds a hop but no path diversity
	// (same first-mile link, NAT and failure domain) and can fold the path back
	// onto the source network; for a mux it also starves genuinely-diverse aux
	// legs because the same-LAN peer wins on latency and is re-picked every
	// rotation. Same-LAN peers remain fully usable as direct dial DESTINATIONS —
	// only their use as intermediates is suppressed. The exclusion is computed
	// from live transports via TransportManager.SameLANPeers(SelfPublicIP()).
	ExcludeSameLANHops bool
	// SelfPublicIP returns this visor's current public IP (from STUN), or nil
	// when not yet known. Used only by the ExcludeSameLANHops filter to catch
	// the NAT-hairpin case (a same-LAN peer reached at our own public IP). nil
	// getter or nil result is fine — the private-IP and local-interface /24
	// checks still apply.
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
	// ExcludeRemoteTransportIDs is the DESTINATION-side analog of
	// ExcludeTransportIDs: transport IDs the REVERSE path must not leave the
	// destination over.
	//
	// Why it exists: the setup node hands the destination `respEdge.Forward`,
	// which is the ForwardRule generated for the REVERSE route's first hop
	// (setupnode.go GenerateRules — fwdRules is keyed by each route's
	// Hops[0].From, and the reverse route starts at the destination). So the
	// destination's route group registers one transport per leg, and that
	// transport is exactly `Reverse[0].TpID` of the plan the initiator dialed.
	// appendRouteToGroup then refuses any leg whose transport is already in
	// that set ("refusing to append mux leg over transport %s already in the
	// group"), because two legs over one link break the mux data plane (#3954).
	//
	// The forward and reverse paths are ranked INDEPENDENTLY (pickDisjointPath),
	// and a 0-intermediate direct reverse carries no intermediates to exclude —
	// so ExcludeIntermediatePKs cannot keep a new leg's reverse off the direct
	// transport the destination is already using for the primary leg. Without
	// this field every aux mux leg to such a destination is planned, dialed
	// through the setup node (full ID reservation + intermediary rule install)
	// and then refused: the churn measured on the live setup nodes.
	//
	// Populated by the aux-mux-leg planners from the group's live legs
	// (RouteGroup.remoteLegTransportIDs). Unset for every non-mux dial, which
	// is therefore byte-identical to before.
	ExcludeRemoteTransportIDs []uuid.UUID
	// ExcludeFirstHopPeers / ExcludeFirstHopIPs are the diversify dial's
	// PEER-level first-hop exclusion: the remote visor PKs (and, where the
	// underlying transport exposes one, the remote IPs) that a sibling tunnel to
	// the same exit already leaves over.
	//
	// ExcludeTransportIDs alone is not enough, because one peer commonly answers
	// on SEVERAL transports: this visor holds an stcpr, a squicr and a sudph
	// transport to the same exit host. Excluding only the sibling's transport ID
	// left the other two as "free first hops", and a diversify dial took the
	// squicr twin — same host, same NIC, same physical path — so the two tunnels
	// shared one link and split it instead of summing (measured 2026-09-17: 50 MB
	// up 2.57 MB/s, down 5.64 on a 29/21 MB split, against 8.36-8.49 down on two
	// genuinely disjoint routes). Excluding the PEER makes every transport to
	// that peer unavailable, so the candidates are the other intermediates — the
	// disjointness the RFC promises.
	//
	// The IP list catches the same host reached under a different PK. Like the
	// transport-ID exclusion these are a soft preference: a dial that can find
	// nothing else still falls back to a shared first hop rather than failing.
	ExcludeFirstHopPeers []cipher.PubKey
	ExcludeFirstHopIPs   []string
	// Datagram, when true, asks the dial to build a faithful-UDP
	// DatagramRouteGroup sibling over the established route (#2607).
	// The route's reliable RouteGroup is still set up exactly as
	// usual (and is what carries the one-time Noise handshake whose
	// exported session key keys the datagram AEAD); the sibling is
	// built alongside it once the handshake completes. The accept
	// side opts in independently via RegisterDatagramPort — both ends
	// must locally intend datagram mode for it to work.
	Datagram bool
	// MinHops, when > 0, is the per-call minimum hop count constraint.
	// Overrides Config.MinHops for this dial only — needed by callers
	// that want a non-direct path even when the visor's global
	// min_hops is 1 (e.g. `cli visor ping mux-bw --min-hops 2`, which
	// must force every dial through an intermediate to test the
	// "mux via intermediates > direct" bandwidth hypothesis without
	// requiring the operator to bump visor-global config).
	//
	// Setting MinHops >= 2 also suppresses the direct-transport
	// fast path inside DialRoutes (the existing
	// "if r.isTpdExist(rPK) { MinHops = 1 }" downgrade is skipped),
	// since the caller has explicitly asked NOT to use direct.
	//
	// 0 = inherit Config.MinHops (legacy / single-route callers).
	MinHops int
	// ExcludeIntermediatePKs lists intermediate-visor PKs that route-
	// finder paths must NOT contain. Source + destination are never
	// excluded (they're endpoints, not intermediates). The mux loop
	// populates this with the intermediates of routes already
	// established so that subsequent routes are constructed through
	// different intermediate paths — disjoint in the intermediate-PK
	// set sense. Applied in both the HTTP route-finder path (post-
	// filter response) and the local route-calc fallback (filter
	// candidates).
	//
	// Disjoint-intermediate routing is AUTOMATIC for the mux loop
	// (MuxRoutes > 1). Callers that want overlapping intermediates
	// must dial with explicit ForwardHops/ReverseHops (which bypass
	// the route-finder entirely). This field is also exposed so
	// callers outside the mux loop can pre-populate exclusions if
	// they have constraints to express.
	ExcludeIntermediatePKs []cipher.PubKey
	ExcludeDMSG            bool // Exclude DMSG transports (for mux — DMSG is a relay, not suitable for multiplexing)
	// DiversifyTransports opts this dial into visor-side auto-
	// diversification for bandwidth aggregation (docs/mux_aggregation_rfc.md
	// step 3). When set, DialRoutes looks up THIS visor's currently-live
	// route groups to the SAME destination PK:port and seeds
	// ExcludeTransportIDs / ExcludeIntermediatePKs with their first-hop
	// transports + intermediates, so a new tunnel to an exit leaves over a
	// DIFFERENT first-hop transport than the tunnels already established to
	// it — their throughputs then SUM instead of splitting one link.
	//
	// It is bounded and safe by construction: the exclusions are added ONLY
	// when >= 1 sibling route group to the exact same dst already exists (the
	// skysocks multi-tunnel "tunnel 2..N" case). A lone dial (tunnel 1, or
	// any app that dials a dst once) finds no sibling and is byte-identical
	// to today. It reuses the mux's own disjoint machinery, but across route
	// groups rather than across legs within one group. Set by the
	// skysocks-client for its extra tunnels; unset everywhere else, so
	// single-dials, control-plane forwards and same-LAN/direct dials are
	// untouched. Falls back gracefully — if no disjoint transport is free the
	// dial proceeds on a shared path (a shared tunnel beats no tunnel).
	DiversifyTransports bool
	// RequireDisjointFirstHop turns the diversify PREFERENCE above into a
	// REQUIREMENT: rather than conceding a shared first hop when nothing
	// disjoint is free, the dial fails with ErrNoDisjointFirstHop. Only
	// meaningful together with DiversifyTransports (without siblings there is
	// nothing to be disjoint from, and the dial proceeds as usual).
	//
	// It exists so a caller that is GROWING a pool of sibling tunnels can tell
	// "the topology has more disjoint paths to offer" from "it has none left".
	// The skysocks standby pool dials with it set and stops filling on the
	// first ErrNoDisjointFirstHop — the tunnel-level twin of the mux's
	// "no disjoint path available right now; settling at current degree".
	// A shared extra tunnel aggregates nothing, so for that caller a shared
	// path is not a lesser success but a wrong answer.
	RequireDisjointFirstHop bool
	// TunnelRole records what the DIALER intends this route group to be:
	// "active" (it carries streams) or "standby" (it is held open, measured
	// and ready to take over). Set by the skysocks client; empty everywhere
	// else, and empty is the only value a non-tunnel route group ever has.
	// Surfaced as MuxInfo.TunnelRole. It is the dialing end's own label — the
	// accepting end (the exit) has no idea which of its peers' tunnels are in
	// standby, so this field is always empty there.
	TunnelRole string
	// AdoptReservePort, when set, turns the dial into an ADOPTION: instead of
	// setting up a new route, DialRoutes takes the leg reserve (a split's
	// standalone group, leg_split.go) toward the same peer whose far-end port
	// is this one, re-points its chain at the dial's own descriptor and runs
	// the ordinary handshake on it (leg_adopt.go). It fails — and the caller
	// dials the usual way — when no such reserve exists or the peer does not
	// answer. 0 = an ordinary dial.
	AdoptReservePort routing.Port
	// LocalOnly takes only the 0-hop direct path, over a transport to a peer
	// on this visor's local network, made on demand. It never sets up a route.
	LocalOnly bool
	// dialNotes is the decision trail DialRoutes writes as it picks a route —
	// sibling exclusions, candidate filtering, the first hop it settled on —
	// which finishDial records on the group as a MuxEventDialDecision, so a
	// tunnel that landed on a shared first hop says why in `visor state`.
	dialNotes []string
	// Distribution overrides the route group's per-packet
	// distribution strategy when set (Mode != DistributionUnset).
	// Populated either by a routing-policy script (see
	// DialAdjustment.Distribution) or directly by a CLI caller
	// constructing DialOptions. Zero-value means "use the
	// router's visor-wide muxMode default."
	Distribution DistributionConfig
	KeepAlive    time.Duration // Route keepalive (0 = DefaultRouteKeepAlive). Routes idle longer expire.
	// ParallelRouteSetup, when > 0, overrides Config.ParallelRouteSetup
	// for this dial only — the number of candidate route groups whose
	// setup is raced concurrently (first to complete its handshake wins).
	// 1 forces sequential setup for this dial; 0 inherits the visor
	// config. See Config.ParallelRouteSetup.
	ParallelRouteSetup int
	// AppName is the originating app's name. Set by appnet's
	// DialContextWithOptions when the caller threaded a context
	// carrying it (RPCIngressGateway.Dial uses appnet.WithAppName).
	// router-side: scopedLog prefers this over AppLookup-by-port,
	// since DialRoutes is invoked with an ephemeral source port that
	// isn't the app's registered SetAppPort value.
	AppName string

	// ForwardMinHops / ReverseMinHops are per-direction overrides for
	// MinHops. When > 0 they take precedence over the symmetric
	// MinHops field for THAT direction only. Use case: bandwidth-
	// asymmetric workloads (HTTP GET = tiny upstream, bulk downstream)
	// where the user wants e.g. direct stcpr for the forward leg but
	// multi-hop for the reverse-direction bulk payload.
	//
	// 0 (the default) means "inherit MinHops" — back-compat for
	// callers that only care about symmetric routes.
	//
	// Resolution at use site (see resolveDirMinHops): if the per-
	// direction override is > 0 it wins; else MinHops; else
	// Config.MinHops; else the global default.
	ForwardMinHops int
	ReverseMinHops int

	// ForwardMuxRoutes / ReverseMuxRoutes are per-direction overrides
	// for MuxRoutes. When > 1 they take precedence over the symmetric
	// MuxRoutes field for THAT direction's route count.
	//
	// Use case: the operator's "direct upstream + multi-hop downstream"
	// test — set ForwardMuxRoutes=1 and ReverseMuxRoutes=4 to open a
	// single forward leg (the GET request rides one TCP socket) while
	// the reverse direction aggregates the bulk payload across 4
	// multi-hop legs. The data plane already supports forward rules and
	// reverse rules being different counts (the read path is by route-id
	// lookup, not slice index), so this is purely a setup-side change.
	//
	// 0 (the default) means "inherit MuxRoutes" for that direction.
	// When the caller wants strictly N=1 on a side they should set it
	// to 1 explicitly (not 0) since 0 still falls through to MuxRoutes.
	ForwardMuxRoutes int
	ReverseMuxRoutes int

	// RotationIntervalSeconds, when > 0, instructs the route group
	// to fire its rotation hook every N seconds after setup. The
	// hook can drop legs and/or add new ones, enabling bandwidth-
	// spreading policies that rotate across the eligible-peer set.
	// Populated by the policy layer (DialAdjustment) from
	// RouteSpec.RotationIntervalSeconds; zero = no rotation.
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

// EffectiveMinHops returns the per-direction min-hops constraint:
// forward=true → ForwardMinHops if > 0 else MinHops; forward=false →
// ReverseMinHops if > 0 else MinHops. Callers (the route-finder query
// site + the local-BFS fallback) read this once per direction to
// support bandwidth-asymmetric workloads where forward (small uplink)
// can use direct/short paths while reverse (bulk downlink) is forced
// onto multi-hop.
//
// Returns 0 when opts is nil or both per-direction + symmetric fields
// are 0 — preserves the caller's "inherit Config.MinHops" semantic.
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

// EffectiveMuxRoutes returns the per-direction mux-route count:
// forward=true → ForwardMuxRoutes if > 0 else MuxRoutes; forward=false →
// ReverseMuxRoutes if > 0 else MuxRoutes. Callers (establishMuxRoutes,
// the dial-shape logger) read this once per direction to support
// asymmetric mux topologies — most commonly 1 forward + N reverse
// for download-heavy workloads.
//
// Returns 0 when opts is nil or all relevant fields are 0; preserves
// the "single route" default behavior.
func (o *DialOptions) EffectiveMuxRoutes(forward bool) int {
	if o == nil {
		return 0
	}
	// A direct-transport-only dial (--direct / EnsureDirectTransport) is a 1-hop
	// control-plane route by definition. The adaptive policy must NOT grow a
	// warm-standby mux over it — that re-introduces exactly the multi-hop churn
	// --direct exists to avoid (a control forward spread across rotating 2-hop
	// legs). Force a single route regardless of any policy-set MuxRoutes.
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

// AnyMinHopsConstraint reports whether the caller has set any min-hops
// constraint (symmetric or per-direction). Used at the direct-tp
// downgrade site in DialRoutes: if either direction wants multi-hop,
// the "transport-exists → drop MinHops to 1" optimization should be
// suppressed (mirroring the existing opts.MinHops > 1 check).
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

	// DialRoutes dials to a given visor of 'rPK'.
	// 'lPort'/'rPort' specifies the local/remote ports respectively.
	// A nil 'opts' input results in a value of '1' for all DialOptions fields.
	// A single call to DialRoutes should perform the following:
	// - Find routes via RouteFinder (in one call).
	// - Setup routes via SetupNode (in one call).
	// - Save to routing.Table and internal RouteGroup map.
	// - Return RouteGroup if successful.
	DialRoutes(ctx context.Context, rPK cipher.PubKey, lPort, rPort routing.Port, opts *DialOptions) (net.Conn, error)
	PingRoute(ctx context.Context, rPK cipher.PubKey, lPort, rPort routing.Port, opts *DialOptions) (net.Conn, error)

	// DialRoutesDatagram dials a faithful-UDP (#2607) route. It performs a
	// normal DialRoutes (forcing opts.Datagram=true so the reliable route's
	// Noise handshake also keys a DatagramRouteGroup sibling), then returns
	// both the reliable conn (which the caller must keep alive — closing it
	// tears down the route and the sibling) and the datagram sibling. Errors
	// if the peer did not also register datagram intent for the port (no
	// sibling registered).
	DialRoutesDatagram(ctx context.Context, rPK cipher.PubKey, lPort, rPort routing.Port, opts *DialOptions) (net.Conn, *DatagramRouteGroup, error)

	// RegisterDatagramPort / UnregisterDatagramPort mark a local port as
	// faithful-UDP-capable (#2607). The accept side builds a datagram
	// sibling only for routes whose local port is registered.
	RegisterDatagramPort(port routing.Port)
	UnregisterDatagramPort(port routing.Port)

	// AcceptDatagram blocks until an accept-side datagram sibling is
	// available (or ctx/visor is done), returning it and the local port
	// it targets. Drained by the forwarded_ports.udp server loop.
	AcceptDatagram(ctx context.Context) (*DatagramRouteGroup, routing.Port, error)

	// AcceptRoutes should block until we receive an AddRules packet from SetupNode
	// that contains ConsumeRule(s) or ForwardRule(s).
	// Then the following should happen:
	// - Save to routing.Table and internal RouteGroup map.
	// - Return the RoutingGroup.
	AcceptRoutes(context.Context) (net.Conn, error)
	SaveRoutingRules(rules ...routing.Rule) error
	ReserveKeys(n int) ([]routing.RouteID, error)
	IntroduceRules(rules routing.EdgeRules) error
	Serve(context.Context) error
	SetupIsTrusted(cipher.PubKey) bool
	SetMinHop(uint16)

	// EffectiveMinHops resolves a dial's min-hops constraint from the
	// per-dial options and the visor-global setting together. Exposed
	// because callers OUTSIDE the router take dial shortcuts that bypass
	// route setup — appnet's direct dial above all — and cannot honor the
	// operator's constraint without being able to ask what it is.
	EffectiveMinHops(opts *DialOptions) uint16
	SetExistingTPOnly(bool)
	SetForceLocalRoutes(bool)
	// SetDstTransportOracle wires the RSN-oracle 2-hop route path's
	// destination-transport oracle (see rsn_oracle_routes.go). nil leaves the
	// path inert.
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
	// GrowMuxFromPool grows the tunnel route group this visor dialed from
	// localPort by up to legs additional mux legs, taking the plans from the
	// app's STANDBY tunnels to the same exit (already ranked, first-hop
	// transport already up) and falling back to GrowMuxRoute's route-finder
	// path for whatever the pool cannot cover. See pool_legs.go.
	GrowMuxFromPool(localPort routing.Port, legs, minHops int) (int, error)
	RemoveMuxRouteByTransport(desc routing.RouteDescriptor, tpID uuid.UUID) error

	// SetMuxDirectionForApp applies a manual unidirectional direction pin
	// (routing.DirectionAuto / DirectionPinDefault / DirectionPinFlipped) to
	// EVERY active directional route group tagged with the named app (a proxy
	// session can hold several concurrent rg's). Returns how many groups the
	// pin was applied to; errors when the app has no active directional group.
	SetMuxDirectionForApp(appName string, mode byte) (int, error)

	// RouteGroupHops returns the stored forward route hops for the route group
	// matching the given descriptor (or its inversion). Returns nil if no
	// matching route group is found.
	RouteGroupHops(desc routing.RouteDescriptor) []RouteHopInfo

	// DialHook returns the configured routing-policy hook (nil
	// if none configured). Visor wiring uses this to bridge the
	// policy into non-router dial paths like VStreamMux's direct
	// dial — the policy script's BeforeDial fires there too with
	// ctx.is_direct_dial=true.
	DialHook() DialHook

	// RouteGroupMuxInfo returns a snapshot of per-leg mux state for
	// the rg matching desc (or its inversion). Returns false when no
	// matching active rg is found. Used by 'cli proxy mux-info' to
	// surface per-leg bandwidth + latency for diagnostic purposes.
	RouteGroupMuxInfo(desc routing.RouteDescriptor) (MuxInfo, bool)

	// RouteGroupMuxInfoForApp returns mux snapshots for every active
	// rg whose source port maps (via AppLookup) to the named app.
	// One app may have multiple rg's at once (e.g. each SOCKS5
	// client connection to skysocks-client gets its own rg). Returns
	// an empty slice if no rg's are active for the app.
	RouteGroupMuxInfoForApp(appName string) []MuxInfo

	// RouteGroupMuxInfoAll returns mux snapshots for EVERY active
	// route group, regardless of the app it is tagged with. Powers the
	// whole-runtime `cli visor state` view where the per-leg mux shape
	// of all route groups (not just one app's) is wanted at once.
	RouteGroupMuxInfoAll() []MuxInfo

	// CloseRouteGroupsForApp closes and de-registers every route group
	// tagged with appName — the app's own tunnels plus the sibling groups
	// a multi-tunnel dial (--tunnels N) created alongside them. Returns
	// the number of groups closed. Called when the app stops, so a group
	// the app will never read from again does not keep refreshing its
	// rules by keep-alive and does not show up in `proxy mux info` (or
	// the --route reconcile count) for a stopped app.
	CloseRouteGroupsForApp(appName string) int

	// MuxEvents returns the bounded history of route-group and mux-leg
	// changes — each add, removal, park, re-home and group close with the
	// reason the code gave and who initiated it. This is where to look when
	// a leg that was in `proxy mux info` is gone: the visor log ring holds
	// minutes, this holds the events.
	MuxEvents() []MuxEvent

	// MuxCounters returns the whole-router cumulative counters (tunnel
	// promotions, leg re-homes sent/received/acked/failed, forward fan-out
	// engage/release) that the bounded MuxEvents ring above does not retain
	// once it wraps.
	MuxCounters() MuxCounters

	// NoteTunnelEvent records an event the APP that holds a tunnel decided —
	// a standby tunnel promoted into the active set, an active one parked, a
	// dead one retired — on the route group dialed from localPort, and
	// updates that group's TunnelRole when role is non-empty.
	//
	// It exists because the two halves of the answer live in different
	// processes. Only the app knows which of its tunnels carries streams;
	// only the router knows which transport and route the tunnel leaves over,
	// and only the router owns the event ring `visor state --select diag`
	// reads. The app names the tunnel by the local port it dialed from — the
	// one identifier it is handed at dial time (DialResp.LocalPort) — and the
	// router fills in the rest.
	//
	// Reports whether a route group with that local port was found. Both
	// sides of the descriptor are tried, so it works for a group keyed by
	// either the dialing or the mirrored descriptor.
	NoteTunnelEvent(localPort routing.Port, event, reason, role string) bool

	// Routing table related methods
	RoutesCount() int
	Rules() []routing.Rule
	Rule(routing.RouteID) (routing.Rule, error)
	SaveRule(routing.Rule) error
	DelRules([]routing.RouteID)
}

// Router implements visor.PacketRouter. It manages routing table by
// communicating with setup nodes, forward packets according to local
// rules and manages route groups for apps.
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
	// sameLANPeersFn overrides where the same-LAN peer set comes from. nil in
	// production — sameLANExcludedPKs then asks the transport manager
	// (Manager.SameLANPeers, the #4253 check). Present so the LAN-neighbor
	// refusal can be exercised without standing up real transports.
	sameLANPeersFn   func() []cipher.PubKey
	forceLocalRoutes atomic.Bool // when true, skip route finder and use local route calculation
	// responderBulkSpread, when true (the default), puts a mux-enabled
	// responder route group into the capacity bulk-spread distribution so the
	// download it serves aggregates bandwidth across its legs instead of
	// piling onto the single fastest leg (the auto/latency-weighted default).
	// See router_serve.go. Runtime-settable via SetResponderBulkSpread.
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
	// dstTpOracle fetches a destination visor's OWN transport list
	// authoritatively from the destination (via an RSN-signed transport-query),
	// for the RSN-oracle 2-hop route path (rsn_oracle_routes.go). nil by default
	// → the oracle path is inert. Set via SetDstTransportOracle.
	dstTpOracle   DstTransportOracle
	dstTpOracleMu sync.Mutex

	// tpListFetcher reads other visors' signed transport lists over transports
	// for 3-hop routes. Set via SetTransportListFetcher.
	tpListFetcher TransportListFetcher
	tpListMu      sync.Mutex
}

// DstTransportOracle fetches a destination visor's OWN transport list
// authoritatively from the destination. It is the router-facing seam for the
// RSN-oracle 2-hop route path: the router calls DstTransports(src, dst) and
// computes the 2-hop route locally from the result. The visor implements it
// (typically via fetchDstTransportsViaOracle / NewDmsgRSNOracle) since it owns
// the RSN RPC connection and the S->D delivery transport; the router stays
// decoupled from both. Declared here (unbuilt-tagged) so the Router interface
// referencing it compiles on every target.
type DstTransportOracle interface {
	DstTransports(ctx context.Context, src, dst cipher.PubKey) ([]*transport.Entry, error)
}

// SetDstTransportOracle installs the oracle that fetches a destination's own
// transport list, enabling the RSN-oracle 2-hop route path. Until this is
// called the path stays inert (fetchBestRoutes falls through to its existing
// route-finder / TPD behavior). The visor implements the oracle by
// asking the RSN to sign a transport-query and delivering it to the destination
// (fetchDstTransportsViaOracle is the reference building block).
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

// scopedLog returns a logger augmented with app_name=<n> when the
// configured AppLookup resolves lPort to an app, otherwise the
// router's bare logger. Callers use the returned logger for
// rg-scoped entries so 'cli proxy start --verbose' can filter on
// the field. Cheap on the no-lookup path (returns the bare logger
// directly).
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

// scopedLogForOpts returns a logger augmented with app_name=<n> when
// opts carries an AppName (set via the appnet.WithAppName context
// path), falling back to the port-based scopedLog. Used in DialRoutes
// where the lPort is an ephemeral port that doesn't resolve via
// AppLookup, but the caller has already threaded the canonical name
// through DialOptions.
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
	// Default a mux responder to capacity bulk-spread for the downloads it
	// serves (see router_serve.go); operators can disable via
	// SetResponderBulkSpread(false).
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

// SetTransitPaused refuses (true) or allows again (false) acting as an
// intermediate hop on another visor's route, on top of Config.NoTransit.
// Routes that start or end here are not affected.
func (r *router) SetTransitPaused(p bool) { r.transitPaused.Store(p) }
