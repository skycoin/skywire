// Package visorapi pkg/visor/visorapi/state.go c3-vis-core
package visorapi

import (
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/gcmon"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// StateSnapshot is the secrets-free live state for `skywire cli visor state`. It must never
// hold secret keys, and a failed section is left nil with the reason in Notes.
type StateSnapshot struct {
	At        time.Time `json:"at"`
	Suspended bool      `json:"suspended"`

	Summary       *Summary                         `json:"summary,omitempty"`
	Health        *HealthInfo                      `json:"health,omitempty"`
	ServiceHealth []ServiceHealthEntry             `json:"service_health,omitempty"`
	RoutingStats  *routing.RoutingTableStats       `json:"routing_stats,omitempty"`
	RouteGroups   int                              `json:"route_groups"`
	RoutingPolicy *RoutingPoliciesSummary          `json:"routing_policy,omitempty"`
	Apps          []*appserver.AppState            `json:"apps,omitempty"`
	Transports    []*TransportSummary              `json:"transports,omitempty"`
	Persistent    []transport.PersistentTransports `json:"persistent_transports,omitempty"`
	Modules       *ModulePresence                  `json:"modules,omitempty"`

	// RouterConfig is the routing config in force at runtime, which may differ from the file.
	// It does not reflect per-app routing policy.
	RouterConfig *EffectiveRoutingConfig `json:"router_config,omitempty"`
	// MuxRouteGroups is the per-leg mux shape of every active route group, as RouteGroupMuxInfo
	// returns it.
	MuxRouteGroups []MuxRouteGroupInfo `json:"mux_route_groups,omitempty"`

	// MuxCounters are whole-router cumulative mux tallies that the bounded event ring loses
	// once it wraps. Built with --select mux.
	MuxCounters *router.MuxCounters `json:"mux_counters,omitempty"`

	// Pool is one row per "standby" route group on this end, projected from the MuxRouteGroups
	// entries.
	Pool []PoolTunnelInfo `json:"pool,omitempty"`

	// CXOFeeds is the publish health of each CXO feed (system first). A frozen stats feed is
	// why TPD under-reports a visor's transports.
	CXOFeeds []CXOFeedState `json:"cxo,omitempty"`

	Services []EmbeddedServiceState `json:"services,omitempty"`

	// TPDLeafPub says whether the transport manager holds the CXO tp-list publisher and why not.
	// Without it registration falls back to HTTP.
	TPDLeafPub *TPDLeafPublisherState `json:"tpd_leaf_publisher,omitempty"`

	// Proxy is the skysocks proxystatus snapshot (mux telemetry, running, range split). Built
	// only for `--select proxy`.
	Proxy *proxystatus.Snapshot `json:"proxy,omitempty"`

	// Diag is the in-process plumbing view (see DiagSnapshot), cheap and in the default
	// snapshot.
	Diag *DiagSnapshot `json:"diag,omitempty"`

	// Runtime is GC and memory from runtime/metrics over 1 and 5 minutes, the same on Go and
	// TinyGo. It is in the default snapshot.
	Runtime *gcmon.State `json:"runtime,omitempty"`

	// Roles is what the visor does for the network (dmsg server, relay, transit refusal). See
	// RolesSnapshot. It is in the default snapshot.
	Roles *RolesSnapshot `json:"roles,omitempty"`

	// Network is the public IP, NAT class and advertised LAN addresses, and
	// the last change of network the visor acted on. See NetworkState.
	Network *NetworkState `json:"network,omitempty"`

	// Notes collects per-section errors ("routing: <err>") so the snapshot is
	// self-describing about what it could and could not read.
	Notes []string `json:"notes,omitempty"`
}

// State*-select keys name StateSnapshot subtrees, so the server builds only those. Keys
// match JSON field names or a short alias, so --jq expressions transfer.
const (
	SelectSummary    = "summary"    // summary
	SelectHealth     = "health"     // health + service_health
	SelectRouting    = "routing"    // routing_stats + route_groups + routing_policy + router_config
	SelectMux        = "mux"        // mux_route_groups + mux_counters (+ route_groups count)
	SelectPool       = "pool"       // pool: the standby-tunnel pool table
	SelectApps       = "apps"       // apps
	SelectTransports = "transports" // transports + persistent_transports
	SelectModules    = "modules"    // modules
	SelectCXO        = "cxo"        // cxo feed publish-health
	SelectServices   = "services"   // deployment services the visor embeds: stores, CXO aggregators and publishers
	SelectProxy      = "proxy"      // visor-side proxystatus snapshot (skysocks); opt-in only
	SelectDiag       = "diag"       // router intake, transport queues/handlers, vstream, dmsg ping/relay, runtime
	SelectRoles      = "roles"      // in-process dmsg server, dmsg relay (both directions), transit refusal
	SelectRuntime    = "runtime"    // GC and memory metrics from runtime/metrics, with 1m and 5m windows
	SelectNetwork    = "network"    // public IP, NAT class, advertised LAN addresses, last network move
)

// StateSelectKeys is the documented set of --select keys, in help order.
var StateSelectKeys = []string{
	SelectSummary, SelectHealth, SelectRouting, SelectMux, SelectPool,
	SelectApps, SelectTransports, SelectModules, SelectCXO, SelectServices, SelectProxy, SelectDiag,
	SelectRoles, SelectRuntime, SelectNetwork,
}

// stateSelectAliases maps JSON field names to --select keys for aliased sections, or
// `--select mux_route_groups` would silently build nothing.
var stateSelectAliases = map[string]string{
	"mux_route_groups":      SelectMux,
	"routing_stats":         SelectRouting,
	"route_groups":          SelectRouting,
	"routing_policy":        SelectRouting,
	"router_config":         SelectRouting,
	"service_health":        SelectHealth,
	"persistent_transports": SelectTransports,
}

// StateFieldSet is the parsed --select set. Nil means the default full snapshot (proxy stays
// opt-in), and unknown entries become a Note.
type StateFieldSet map[string]bool

// NewStateFieldSet parses the requested field keys. An empty/nil fields slice
// returns a nil set, i.e. build the full default snapshot.
func NewStateFieldSet(fields []string) StateFieldSet {
	if len(fields) == 0 {
		return nil
	}
	set := make(StateFieldSet, len(fields))
	for _, f := range fields {
		if f == "" {
			continue
		}
		if alias, ok := stateSelectAliases[f]; ok {
			f = alias
		}
		set[f] = true
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// Has reports whether section k should be built. A nil set (no --select) builds
// every default section; proxy is never a default section (see wantProxy).
func (s StateFieldSet) Has(k string) bool {
	if k == SelectProxy {
		return s != nil && s[k]
	}
	return s == nil || s[k]
}

// PoolTunnelInfo is one standby-tunnel pool row, from the leading leg of a "standby"
// MuxRouteGroupInfo. See poolTableFrom.
type PoolTunnelInfo struct {
	// LocalPort is the standby route group's local port (Desc.SrcPort on this end).
	LocalPort routing.Port `json:"local_port"`
	// FirstHopPK/TpType are the leading leg's remote pk and transport type.
	FirstHopPK string `json:"first_hop_pk,omitempty"`
	TpType     string `json:"tp_type,omitempty"`
	// Hops is the leading leg's forward hop count (1 for a direct route).
	Hops int `json:"hops"`
	// CapacityPriorBps is the leading leg's PRIOR throughput estimate — the
	// value the pool ranks candidates by before it has measured one.
	CapacityPriorBps float64 `json:"capacity_prior_bps,omitempty"`
	// AuditionAgeMS is how long this standby tunnel has been held open,
	// pinged and measured without carrying a stream (MuxRouteGroupInfo.AgeMS).
	AuditionAgeMS float64 `json:"audition_age_ms,omitempty"`
	// LegSource names where the leading leg came from when it is not this
	// group's own dial (e.g. "standby :4, re-homed in place").
	LegSource string `json:"leg_source,omitempty"`
	// Legs is this standby tunnel's total leg count.
	Legs int `json:"legs"`
}

// EffectiveRoutingConfig is the runtime routing config. The first five fields come from the
// live router, and cascade setup and PolicyPerDial from the config.
type EffectiveRoutingConfig struct {
	MinHops                 uint16   `json:"min_hops"`
	ForceLocalRoutes        bool     `json:"force_local_routes"`
	ExistingTPOnly          bool     `json:"existing_tp_only"`
	TransportPreference     []string `json:"transport_preference,omitempty"`
	EnableCascadeRouteSetup bool     `json:"enable_cascade_route_setup"`
	PolicyPerDial           string   `json:"policy_per_dial,omitempty"`
}

// ModulePresence reports which optional subsystems are wired. False means not configured or
// not started.
type ModulePresence struct {
	StatsTracker       bool `json:"stats_tracker"`
	UptimeRecorder     bool `json:"uptime_recorder"`
	EmbeddedTPS        bool `json:"embedded_transport_setup"`
	EmbeddedRouteSetup bool `json:"embedded_route_setup"`

	// ExecWasm describes the js/wasm module this visor serves for the desk.
	ExecWasm *ExecWasmInfo `json:"exec_wasm,omitempty"`
}

// ExecWasmInfo describes the js/wasm module a visor serves for the desk.
type ExecWasmInfo struct {
	// Path is the module on disk.
	Path string `json:"path"`
	// Version and Revision are from the manifest beside it, when there is one.
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"`
	// Stamp is the served content fingerprint, which the page polls.
	Stamp string `json:"stamp,omitempty"`
	// Source is the visor the module is refreshed from when the desk is
	// opened. Empty when it is not refreshed.
	Source string `json:"source,omitempty"`
}

// RolesSnapshot is the `roles` section of a StateSnapshot.
type RolesSnapshot struct {
	// PK is the visor's own public key — the key the own-key dmsg server and
	// the relay acceptor both answer under.
	PK cipher.PubKey `json:"pk"`
	// NoTransit reports routing.no_transit: this visor refuses to be an
	// INTERMEDIATE hop on someone else's route (its own edges still work).
	NoTransit bool `json:"no_transit"`

	DmsgServer DmsgServerRole `json:"dmsg_server"`
	DmsgRelay  DmsgRelayRole  `json:"dmsg_relay"`
}

// DmsgServerRole is the in-process dmsg server (dmsg.server.* in the config).
type DmsgServerRole struct {
	// Enabled is what the config asks, Running what started. Enabled && !Running can mean no
	// dmsg discovery PK to register with.
	Enabled bool `json:"enabled"`
	Running bool `json:"running"`
	// Mode is "own_key" (visor's PK and dmsg client) or "config_path" (standalone service on its
	// own key), empty if no server.
	Mode string `json:"mode,omitempty"`
	// PK is the key the server registers under: the visor's own key in
	// "own_key" mode, the config file's key in "config_path" mode.
	PK cipher.PubKey `json:"pk,omitempty"`
	// OwnKey is true when the server shares the visor's identity, i.e. one
	// discovery entry carries both the Client and the Server section.
	OwnKey bool `json:"own_key"`
	// SharedTransportPort means the server uses the transport port's TCP multiplexer, so no
	// second port is bound or forwarded.
	SharedTransportPort bool   `json:"shared_transport_port"`
	LocalAddress        string `json:"local_address,omitempty"`
	PublicAddress       string `json:"public_address,omitempty"`
	ConfigPath          string `json:"config_path,omitempty"`
	// StartedAt is when the server was started (zero when it is not running).
	StartedAt time.Time `json:"started_at,omitempty"`
	// SessionCount is the server's own session count, with peers (server links) kept apart from
	// Clients. Only set in own_key mode.
	SessionCount int                `json:"session_count"`
	PeerCount    int                `json:"peer_count"`
	Clients      []DmsgServerClient `json:"clients,omitempty"`
}

// DmsgServerClient is one session of the in-process dmsg server: key, open streams and
// whether it is a peer server.
type DmsgServerClient struct {
	PK      cipher.PubKey `json:"pk"`
	Streams int           `json:"streams"`
	Peer    bool          `json:"peer,omitempty"`
}

// DmsgRelayRole is both directions of the dmsg relay: the relays this visor
// attaches to, and the peers it relays for.
type DmsgRelayRole struct {
	// Port is the dmsg port the relay acceptor listens on over skynet.
	Port uint16 `json:"relay_port"`
	// RelayPeers are the peers this visor nominated as relays (dmsg.Client.SetRelayPeers).
	RelayPeers []cipher.PubKey `json:"relay_peers,omitempty"`
	// Attached is the RelayPeers with a live session and its carrier. Only "skynet" is a real
	// relay attachment, else it was reached as a plain dmsg server.
	Attached []DmsgRelayAttachment `json:"attached,omitempty"`
	// RelayClients are peers attached to this visor's relay acceptor, with their open streams.
	RelayClients []DmsgRelayClient `json:"relay_clients,omitempty"`
	// RelayedStreams is the relay slots in use and MaxRelayedStreams the cap
	// (dmsg.relay_max_streams). A cap of 0 or less relays for nobody.
	RelayedStreams    int `json:"relayed_streams"`
	MaxRelayedStreams int `json:"max_relayed_streams"`
	// RelayRefused counts streams refused at capacity (dmsg error 308). Dialers cannot tell
	// this from the destination being down.
	RelayRefused int `json:"relay_refused"`
}

// DmsgRelayAttachment is one nominated relay this visor holds a session with.
type DmsgRelayAttachment struct {
	PK        cipher.PubKey `json:"pk"`
	Carrier   string        `json:"carrier"`
	Streams   int           `json:"streams"`
	LatencyMS float64       `json:"latency_ms"`
}

// DmsgRelayClient is a peer attached to this visor as its dmsg relay.
type DmsgRelayClient struct {
	PK      cipher.PubKey `json:"pk"`
	Streams int           `json:"streams"`
}

// DiagSnapshot is the `diag` section of a StateSnapshot.
type DiagSnapshot struct {
	Runtime DiagRuntime `json:"runtime"`
	// Panics counts recovered panics with recent stacks, omitted if none. Unrecovered ones go
	// to skywire-crash.log.
	Panics *DiagPanics `json:"panics,omitempty"`
	// TransportReadQueue is the queue all transport read loops feed and the router drains. When
	// full, every transport stalls, pings included.
	TransportReadQueue *DiagQueue `json:"transport_read_queue,omitempty"`
	// Intake is the router's inbound-path view: unknown/control packets by
	// type, stale-route drops, and each route group's app queue depth.
	Intake *router.IntakeStats `json:"intake,omitempty"`
	// RouteSource is where multi-hop routes came from: the local graph (a
	// hypervisor's attached visors), the route finder, or the local fallback.
	RouteSource *router.RouteSourceStats `json:"route_source,omitempty"`
	// RouteSetup is how route setups were issued (batched, single or fallback for an old setup
	// node) and whether concurrent dials took distinct intermediates.
	RouteSetup *router.SetupPathStats `json:"route_setup,omitempty"`
	// VStream is one entry per virtual-stream mux, with open streams, relay legs and frames for
	// unknown streams.
	VStream []DiagVStreamMux `json:"vstream,omitempty"`
	// Autoconnect is the site limit as this visor applies it.
	Autoconnect *DiagAutoconnect `json:"autoconnect,omitempty"`
	// Dmsg is per-session ping health plus the relay nominee/backoff state.
	Dmsg *DiagDmsg `json:"dmsg,omitempty"`
	// Reach counts the reach cards this visor serves and fetches (reach_card.go).
	Reach *DiagReachCards `json:"reach,omitempty"`
	// SUDPH is this visor's sudph control sessions with the address resolver:
	// how many it opened and why each ended.
	SUDPH *DiagSUDPHControl `json:"sudph,omitempty"`
	// Transports is per-transport liveness and which route-ID-0 handlers are wired. The router
	// drops packet types with none (#4725).
	Transports []DiagTransport `json:"transports,omitempty"`
	// TransportEvents is the last TransportEventRingSize opens and closes with close reasons,
	// oldest first. It outlasts the visor log ring.
	TransportEvents []transport.TransportEvent `json:"transport_events,omitempty"`
	// TransportLastClose is the last close of each of the last TransportLastCloseMax closed
	// transports by ID. Open churn cannot flush it, unlike TransportEvents.
	TransportLastClose map[uuid.UUID]transport.TransportEvent `json:"transport_last_close,omitempty"`
	// DialStats counts outbound dials per type. DialFailures is the last failed dials, which
	// the event ring cannot show as they never opened.
	DialStats    map[string]transport.DialStat `json:"dial_stats,omitempty"`
	DialFailures []transport.DialFailure       `json:"dial_failures,omitempty"`
	// MuxEvents is the last route-group and leg changes with reason and initiator. Use it when
	// a leg vanished but its transport is still open.
	MuxEvents []router.MuxEvent `json:"mux_events,omitempty"`
}

// DiagRuntime is the Go runtime at a glance.
type DiagRuntime struct {
	Goroutines  int     `json:"goroutines"`
	HeapAllocMB float64 `json:"heap_alloc_mb"`
	// HeapLiveMB is the heap still in use after the last GC, where the runtime
	// reports it. HeapAllocMB also counts garbage not yet collected.
	HeapLiveMB float64 `json:"heap_live_mb,omitempty"`
	SysMB      float64 `json:"sys_mb"`
	NumGC      uint32  `json:"num_gc"`
	GoVersion  string  `json:"go_version"`
	// Pressure is the resource pressure that gates automatic transports.
	Pressure *DiagPressure `json:"pressure,omitempty"`
}

// DiagPressure is the visor's resource pressure. While Busy it takes no new
// automatic transports.
type DiagPressure struct {
	Busy bool `json:"busy"`
	// MemAvailMB and MemTotalMB are the machine's, or its cgroup's, memory.
	MemAvailMB float64 `json:"mem_available_mb,omitempty"`
	MemTotalMB float64 `json:"mem_total_mb,omitempty"`
	// GCCPUShare is the share of the visor's CPU spent in GC over the last minute.
	GCCPUShare float64   `json:"gc_cpu_share"`
	Since      time.Time `json:"since"`
}

// DiagPanics is recovered-panic accounting. Count exceeding what Last holds means Last
// wrapped.
type DiagPanics struct {
	Count uint64               `json:"count"`
	Last  []logging.PanicEntry `json:"last,omitempty"`
}

// DiagQueue is a bounded queue's depth and capacity.
type DiagQueue struct {
	Depth    int `json:"depth"`
	Capacity int `json:"capacity"`
}

// DiagVStreamMux is one VStream mux with its counters and one row per live stream (app,
// transport, age, queue depth).
type DiagVStreamMux struct {
	Name string `json:"name"`
	transport.VStreamMuxStats
	StreamList []transport.VStreamInfo `json:"stream_list,omitempty"`
}

// DiagDmsg is the dmsg client's session and relay state.
type DiagDmsg struct {
	// Unpublished: this client publishes no discovery entry (a browser visor).
	Unpublished   bool              `json:"unpublished"`
	Sessions      []DiagDmsgSession `json:"sessions,omitempty"`
	RelayNominees []cipher.PubKey   `json:"relay_nominees,omitempty"`
	RelayingFor   []DiagRelayClient `json:"relaying_for,omitempty"`
	RelayBackoff  []DiagRelayTimer  `json:"relay_backoff,omitempty"`
	RelayDialSkip []DiagRelayTimer  `json:"relay_dial_skip,omitempty"`
	// OverSkynet counts .dmsg dials carried over skynet and those that fell back to dmsg, with
	// the last reason.
	OverSkynet *DiagDmsgOverSkynet `json:"over_skynet,omitempty"`
}

// DiagDmsgOverSkynet is how the visor's dials to .dmsg peers went.
type DiagDmsgOverSkynet struct {
	Skynet    uint64 `json:"skynet"`
	Fallback  uint64 `json:"fallback"`
	LastError string `json:"last_error,omitempty"`
	LastPK    string `json:"last_pk,omitempty"`
	// Failures are the most recent failed dials, newest last.
	Failures []DiagSkynetDialFailure `json:"failures,omitempty"`
}

// DiagSkynetDialFailure is one dial that fell back to dmsg, with what each
// relay it tried answered.
type DiagSkynetDialFailure struct {
	At         time.Time            `json:"at"`
	PK         string               `json:"pk"`
	Dst        string               `json:"dst,omitempty"`
	Error      string               `json:"error"`
	Direct     string               `json:"direct,omitempty"`
	Candidates int                  `json:"candidates"`
	Confirmed  int                  `json:"confirmed"`
	Relays     []DiagSkynetRelayTry `json:"relays,omitempty"`
}

// DiagSkynetRelayTry is one relay's outcome in a failed dial.
type DiagSkynetRelayTry struct {
	Relay     string `json:"relay"`
	Confirmed bool   `json:"confirmed"`
	Stage     string `json:"stage"`
	Error     string `json:"error"`
}

// DiagDmsgSession is one dmsg session's liveness.
type DiagDmsgSession struct {
	PK        cipher.PubKey `json:"pk"`
	Carrier   string        `json:"carrier"`
	Protocol  string        `json:"protocol"`
	Streams   int           `json:"streams"`
	LatencyMS float64       `json:"latency_ms"`
	// PingFails is the consecutive liveness-ping failures; 2 closes the session.
	PingFails int `json:"ping_fails"`
}

// DiagRelayClient is a peer attached to this visor as its dmsg relay.
type DiagRelayClient struct {
	PK      cipher.PubKey `json:"pk"`
	Streams int           `json:"streams"`
}

// DiagRelayTimer is a relay-side backoff or skip with its remaining time.
type DiagRelayTimer struct {
	PK         cipher.PubKey `json:"pk"`
	RemainingS float64       `json:"remaining_s"`
}

// DiagTransport is one transport's liveness and wiring.
type DiagTransport struct {
	ID          uuid.UUID     `json:"id"`
	Remote      cipher.PubKey `json:"remote"`
	Type        string        `json:"type"`
	MissedPongs int64         `json:"missed_pongs"`
	PongSeen    bool          `json:"pong_seen"`
	// LastRecvAgoS is seconds since any packet was received (-1 = never). Pongs flowing while
	// app timeouts climb means router intake, not the link.
	LastRecvAgoS float64 `json:"last_recv_ago_s"`
	// MalformedFrames counts frames whose type byte was outside the known
	// range — the peer wrote a packet whose size field did not match it.
	MalformedFrames int64    `json:"malformed_frames"`
	Handlers        []string `json:"handlers,omitempty"`
}

// DiagReachCards is how dials were answered from peers' own reach cards.
type DiagReachCards struct {
	// Advertised is whether this visor serves its card (ar_transport_limit >= 0).
	Advertised bool `json:"advertised"`
	// Held is how many peers' cards are cached.
	Held int `json:"held"`
	// Fetches, Hits and Misses count card fetches, and lookups a card answered
	// or left to the address resolver.
	Fetches uint64 `json:"fetches"`
	Hits    uint64 `json:"hits"`
	Misses  uint64 `json:"misses"`
}

// DiagSUDPHControl counts sudph control sessions with the AR. Each new one can bind a new
// NAT-mapped address.
type DiagSUDPHControl struct {
	Sessions        uint64            `json:"sessions"`
	ConnectFailures uint64            `json:"connect_failures"`
	Ends            map[string]uint64 `json:"ends,omitempty"`
	LastEnd         string            `json:"last_end,omitempty"`
	LastEndAt       time.Time         `json:"last_end_at,omitzero"`
	// LastSessionSecs is how long the last ended session lived, and
	// CurrentSessionSecs how long the open one has.
	LastSessionSecs    float64 `json:"last_session_secs,omitempty"`
	CurrentSessionSecs float64 `json:"current_session_secs,omitempty"`
}

// DiagAutoconnect is autoconnect's site limit: the sites from the AR feed, our own site and
// how many sudph peers it leaves to site members this cycle.
type DiagAutoconnect struct {
	SiteLinks int      `json:"site_links"`
	SiteTypes []string `json:"site_types,omitempty"`
	// Visors and Sites count the visors grouped into a site and the sites.
	Visors int `json:"visors"`
	Sites  int `json:"sites"`
	// MultiSites counts the sites of more than one visor.
	MultiSites int `json:"multi_sites"`
	// Site is this visor's own site, empty when it is in none.
	Site []cipher.PubKey `json:"site,omitempty"`
	// SudphPeers is the peers the reach feed lists for sudph, and
	// SudphAllowed how many of them the site limit lets this visor dial.
	SudphPeers   int `json:"sudph_peers"`
	SudphAllowed int `json:"sudph_allowed"`
	// DmsgServers is the dmsg servers the visor holds a session with, and
	// DmsgServerTransports how many of them it also reaches over skynet.
	DmsgServers          int `json:"dmsg_servers"`
	DmsgServerTransports int `json:"dmsg_server_transports"`
}
