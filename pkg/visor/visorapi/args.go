// Package visorapi pkg/visor/visorapi/args.go c3-vis-core
package visorapi

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	// RPCPrefix is the prefix used with all RPC calls.
	RPCPrefix = "app-visor"
)

var (
	// ErrNotImplemented occurs when a method is not implemented.
	ErrNotImplemented = errors.New("not implemented")
)

type AppLogsRequest struct {
	// TimeStamp should be time.RFC3339Nano formatted
	TimeStamp time.Time `json:"time_stamp"`
	// AppName should match the app name in visor config
	AppName string `json:"app_name"`
}

// RecentAppLogRequest asks for the recent app-scoped route/transport events +
// log lines captured in the log broadcaster's per-app ring.
type RecentAppLogRequest struct {
	// AppName should match the app name in visor config.
	AppName string `json:"app_name"`
	// Level is the minimum severity ("trace"|"debug"|"info"|"warn"|"error").
	// Empty defaults to "debug".
	Level string `json:"level"`
}

type TransportSummary struct {
	ID     uuid.UUID           `json:"id"`
	Local  cipher.PubKey       `json:"local_pk"`
	Remote cipher.PubKey       `json:"remote_pk"`
	Type   types.Type          `json:"type"`
	Log    *transport.LogEntry `json:"log,omitempty"`
	Setup  bool                `json:"is_setup"`
	Label  transport.Label     `json:"label"`
	// LatencyMS is the smoothed RTT in ms from transport ping/pong (RSN fallback for old
	// peers), 0 if not yet measured. From tp.GetLatency().
	LatencyMS float64 `json:"latency_ms,omitempty"`
	// ThroughputBps is the peak goodput (bytes/sec) observed, a capacity lower bound, 0 until
	// traffic flows. From tp.GetThroughputBps().
	ThroughputBps float64 `json:"throughput_bps,omitempty"`
	// Initiator is true when this visor dialed the transport. It records only who originated
	// it, since traffic is bidirectional.
	Initiator bool `json:"initiator"`
	// RemoteIP is the host of the raw remote address. Empty for dmsg, which relays, so empty
	// means "relayed, not direct". From tp.RemoteIP().
	RemoteIP string `json:"remote_ip,omitempty"`
	// RemoteCountry is RemoteIP's ISO country code from the embedded geoip db, empty when there
	// is no direct IP or no hit.
	RemoteCountry string `json:"remote_country,omitempty"`
	// Endpoint is per-type connection detail from tp.ConnDetails(), without secrets (dmsg gives
	// the server PK only). nil when not serving or no details.
	Endpoint *network.ConnDetails `json:"endpoint,omitempty"`
}

// MarshalJSON omits unset id and PKs, which omitempty cannot do for arrays. Blank entries
// would otherwise cost about 170 bytes each in the node list.
func (ts TransportSummary) MarshalJSON() ([]byte, error) {
	type alias TransportSummary
	out := struct {
		*alias
		ID     *uuid.UUID     `json:"id,omitempty"`
		Local  *cipher.PubKey `json:"local_pk,omitempty"`
		Remote *cipher.PubKey `json:"remote_pk,omitempty"`
	}{alias: (*alias)(&ts)}
	if ts.ID != (uuid.UUID{}) {
		out.ID = &ts.ID
	}
	if !ts.Local.Null() {
		out.Local = &ts.Local
	}
	if !ts.Remote.Null() {
		out.Remote = &ts.Remote
	}
	return json.Marshal(out)
}

type TransportLogEntry struct {
	TpID      uuid.UUID `json:"tp_id"`
	RecvBytes uint64    `json:"recv_bytes"`
	SentBytes uint64    `json:"sent_bytes"`
	Timestamp int64     `json:"timestamp"`
}

type SetAppStatusIn struct {
	AppName string
	Status  string
}

type SetAppErrorIn struct {
	AppName string
	Err     string
}

type StartAppIn struct {
	AppName      string
	LauncherMode string // "internal", "external", or "" for default
}

// SetAppRoutingPolicyIn is an app name and policy path, being "@/path.star", "@/path.wasm",
// inline Starlark, "none" for no policy, or "" for the visor-wide one.
type SetAppRoutingPolicyIn struct {
	AppName string
	Path    string
}

type SetAppAddIn struct {
	AppName    string
	BinaryName string
}

// AppNameIn carries a single app name for RPCs whose only argument
// is the target's name (DeleteApp, etc.).
type AppNameIn struct {
	AppName string
}

type StartVPNClientIn struct {
	PK           cipher.PubKey
	LauncherMode string // "internal", "external", or "" for default
}

type SetAutoStartIn struct {
	AppName   string
	AutoStart bool
}

// SetAppWhitelistIn is a comma-separated list of PKs allowed to use skysocks or
// vpn-server. Empty means any authenticated peer.
type SetAppWhitelistIn struct {
	AppName   string
	Whitelist string
}

type SetAppNetworkInterfaceIn struct {
	AppName string
	NetIfc  string
}

type SetAppPKIn struct {
	AppName string
	PK      cipher.PubKey
}

type SetAppBoolIn struct {
	AppName string
	Val     bool
}

type SetAppStringIn struct {
	AppName string
	Val     string
}

type SetAppMapIn struct {
	AppName string
	Val     map[string]any
}

// SetAppEnvIn carries a single KEY=value mutation for an app's
// environment. Empty Value deletes the entry.
type SetAppEnvIn struct {
	AppName string
	Key     string
	Value   string
}

// SetAppEnvBatchIn is a multi-key env change. Empty values delete.
type SetAppEnvBatchIn struct {
	AppName string
	Env     map[string]string
}

// SetAppArgsIn replaces the entire Args slice on an app.
type SetAppArgsIn struct {
	AppName string
	Args    []string
}

// SetAppSettingsIn replaces the whole live tuning knob set for an app. An
// empty Values is a full reset to the compiled defaults.
type SetAppSettingsIn struct {
	AppName string
	Values  map[string]int64
	// Text carries the LIST knobs, whose payload is a token set rather than an
	// int64. Empty Values AND empty Text is the full reset.
	Text map[string]string
}

// CutAppTunnelIn names one tunnel of one app: the route group port `proxy mux
// info` prints as dst_port.
type CutAppTunnelIn struct {
	AppName string
	RGPort  uint16
}

// SetAppEnvFullIn replaces the entire Env slice on an app.
type SetAppEnvFullIn struct {
	AppName string
	Env     []string
}

// SetAppLauncherModeIn persists the launcher-mode preference.
// Mode is "" / "internal" / "external".
type SetAppLauncherModeIn struct {
	AppName string
	Mode    string
}

type TransportsIn struct {
	FilterTypes   []string
	FilterPubKeys []cipher.PubKey
	ShowLogs      bool
}

type AddTransportIn struct {
	RemotePK         cipher.PubKey
	TpType           string
	Timeout          time.Duration
	Label            string // "user" or "skycoin" (default: "skycoin")
	NoRegister       bool   // skip transport discovery registration (only valid for "user" label)
	SkipLatencyProbe bool   // deprecated: latency is now measured at the transport level
}

type SetSTCPAddrIn struct {
	PK   cipher.PubKey
	Addr string
}

type RouteGroupInfo struct {
	ConsumeRuleID routing.RouteID               `json:"consume_rule_id"`
	FwdRuleID     routing.RouteID               `json:"fwd_rule_id"`
	Desc          routing.RouteDescriptorFields `json:"desc"`
	FwdNextTpID   string                        `json:"fwd_next_tp_id,omitempty"`
	// Initiator is true when this visor dialed the route, false when it was accepted from a
	// remote setup-node request.
	Initiator bool `json:"initiator"`
	// Hops is the stored forward route path (transport IDs, edges, types)
	// for this route group, populated when the route group is active.
	Hops []RouteHopInfo `json:"hops,omitempty"`
}

// MuxRouteGroupInfo is one route-group's mux state plus per-leg
// counters. Returned by RouteGroupMuxInfo for 'cli proxy mux-info'.
type MuxRouteGroupInfo struct {
	Desc routing.RouteDescriptorFields `json:"desc"`
	// FarEndPK is the peer at the other end, the exit for a dialing client. Render this, never
	// Desc, whose DstPK is the local visor on both edges.
	FarEndPK cipher.PubKey `json:"far_end_pk"`
	// AppName is the app that dialed this route group. Empty on the accept
	// side, where this visor is the far end of someone else's dial.
	AppName       string `json:"app_name,omitempty"`
	MuxEnabled    bool   `json:"mux_enabled"`
	SACKEnabled   bool   `json:"sack_enabled"`
	PerFrameNoise bool   `json:"per_frame_noise"`
	// Directional means unidirectional send selection (CapUniDir) is active. Flipped means the
	// direction to leg class mapping is swapped.
	Directional bool `json:"directional,omitempty"`
	Flipped     bool `json:"flipped,omitempty"`
	// FlipPinned is the operator's pin, "auto", "default" or "flipped" (controller dormant
	// until released). Empty on a non-directional mux.
	FlipPinned string `json:"flip_pinned,omitempty"`
	// Distribution is the mux weight mode, such as "auto", "round-robin" or "sticky:5tuple".
	// Empty for a non-mux group.
	Distribution string `json:"distribution,omitempty"`
	// ReorderPending is packets buffered out of order and ReorderGapAgeMS the gap's age. Both
	// rising marks a stalled or black-holing leg.
	ReorderPending  int     `json:"reorder_pending,omitempty"`
	ReorderGapAgeMS float64 `json:"reorder_gap_age_ms,omitempty"`
	// WriteSeq is the total DATA frames this mux has emitted outbound Ã¢ÂÂ a cheap
	// aggregate send-progress counter across all legs.
	WriteSeq uint32 `json:"write_seq,omitempty"`
	// AggSentBytes and AggRecvBytes total what this route group moved across all legs, unlike
	// per-transport totals that include other groups.
	AggSentBytes uint64 `json:"agg_sent_bytes,omitempty"`
	AggRecvBytes uint64 `json:"agg_recv_bytes,omitempty"`
	// AggGoodputBps is the group's current rate (bytes/sec), the sum of per-leg rates, split
	// into AggGoodputUpBps and AggGoodputDownBps.
	AggGoodputBps     float64 `json:"agg_goodput_bps,omitempty"`
	AggGoodputUpBps   float64 `json:"agg_goodput_up_bps,omitempty"`
	AggGoodputDownBps float64 `json:"agg_goodput_down_bps,omitempty"`
	// FEC telemetry. FECEnabled means both peers negotiated CapFEC, repair bytes are the true
	// overhead, and FECReconstructs counts frames recovered.
	FECEnabled         bool         `json:"fec_enabled,omitempty"`
	FECRepairBytesSent uint64       `json:"fec_repair_bytes_sent,omitempty"`
	FECRepairBytesRecv uint64       `json:"fec_repair_bytes_recv,omitempty"`
	FECReconstructs    uint64       `json:"fec_reconstructs,omitempty"`
	Legs               []MuxLegInfo `json:"legs"`
	// Events is the group's recent leg changes with reasons, oldest first. The visor-wide ring
	// is diag.mux_events in `visor state`.
	Events []router.MuxEvent `json:"events,omitempty"`
	// Recovery is the group's loss recovery state on both sender and receiver side, since a
	// reorder wedge fails at both ends. Nil without a mux.
	Recovery *router.MuxRecovery `json:"recovery,omitempty"`
	// TunnelRole is the dialing end's "active" or "standby" label, absent unless a multi-tunnel
	// app. An accepting visor cannot see it, so it is always empty there.
	TunnelRole string `json:"tunnel_role,omitempty"`
	// DisjointRoutes: routes to the far end sharing no intermediate and no first
	// hop; what an auto-sized standby pool holds (0 = not yet counted).
	DisjointRoutes int `json:"disjoint_routes,omitempty"`
	// LegReserve: a standby group a leg split built — composable as a leg,
	// never promotable to a tunnel (it has no app session).
	LegReserve bool `json:"leg_reserve,omitempty"`
	// AgeMS is how long this route group has existed. For a standby tunnel it is how long it
	// has been held and measured without a stream.
	AgeMS float64 `json:"age_ms,omitempty"`
	// Shape is the session's active tunnels and legs ("2x2"), with ShapeTarget and ShapeSource.
	// Advisory, and empty on standby and accept-side groups.
	Shape       string `json:"shape,omitempty"`
	ShapeTarget string `json:"shape_target,omitempty"`
	ShapeSource string `json:"shape_source,omitempty"`
	// ShapeTunnels is the target tunnel count (0 under auto). LastMove and MoveCounts use the
	// names pool_leg_taken, pool_leg_released, tunnel_promoted and tunnel_parked.
	ShapeTunnels int                  `json:"shape_tunnels,omitempty"`
	LastMove     *router.MuxShapeMove `json:"last_move,omitempty"`
	MoveCounts   map[string]uint64    `json:"move_counts,omitempty"`
}

// MuxLegInfo is one route in a mux'd group.
type MuxLegInfo struct {
	Index       int    `json:"index"`
	TransportID string `json:"transport_id"`
	TpType      string `json:"tp_type"`
	RemotePK    string `json:"remote_pk"`
	// Source names where a leg that is not this group's own dial came from —
	// a leg the standby-pool arbiter took ("standby :4, re-homed in place").
	Source string `json:"source,omitempty"`
	// LatencyMS is the first-hop RTT and RouteLatencyMS the true end-to-end latency. Direct is
	// true for a 1-hop route, false for a relayed leg.
	LatencyMS      float64 `json:"latency_ms,omitempty"`
	RouteLatencyMS float64 `json:"route_latency_ms,omitempty"`
	// AckDelayMS is the leg's EWMA send-to-ack delay. InflightBytes and WindowBytes are its
	// unacked bytes and send window (see router.MuxLeg).
	AckDelayMS    float64 `json:"ack_delay_ms"`
	InflightBytes float64 `json:"inflight_bytes"`
	WindowBytes   float64 `json:"window_bytes"`
	Direct        bool    `json:"direct"`
	SentBytes     uint64  `json:"sent_bytes"`
	SentPackets   uint64  `json:"sent_packets"`
	RecvBytes     uint64  `json:"recv_bytes"`
	RecvPackets   uint64  `json:"recv_packets"`
	// PayloadBytes is unique in-order payload delivered, excluding retransmits, so per-leg
	// values sum to the transfer size, unlike RecvBytes.
	PayloadBytes uint64 `json:"payload_bytes"`
	// DupBytes is inbound duplicate data (the peer's spurious retransmits) and RepairBytes FEC
	// repair. With PayloadBytes they decompose RecvBytes.
	DupBytes    uint64 `json:"dup_bytes"`
	RepairBytes uint64 `json:"repair_bytes"`
	// Retransmits counts SACK retransmits on this leg. Alive is false once the transport is
	// closed, and Standby is a warm standby that does not send.
	Retransmits uint64 `json:"retransmits"`
	// GoodputBps is the leg's current EWMA rate of sent plus received bytes/sec, split into up
	// and down. It is 0 until a second sample.
	GoodputBps     float64 `json:"goodput_bps,omitempty"`
	GoodputUpBps   float64 `json:"goodput_up_bps,omitempty"`
	GoodputDownBps float64 `json:"goodput_down_bps,omitempty"`
	Alive          bool    `json:"alive"`
	Standby        bool    `json:"standby"`
	// Hops is the leg's full forward route (every hop to the destination),
	// with full PKs and per-hop transport type + latency where known.
	Hops []MuxHopInfo `json:"hops,omitempty"`
	// CapacityPriorBps is the pool arbiter's prior estimate (router.throughputPrior), used to
	// rank a standby tunnel before it carries anything.
	CapacityPriorBps float64 `json:"capacity_prior_bps,omitempty"`
}

// MuxHopInfo is one forward hop of a mux leg, with full (never truncated) public keys and
// the hop RTT where known.
type MuxHopInfo struct {
	TpID      string  `json:"tp_id"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	TpType    string  `json:"tp_type"`
	LatencyMS float64 `json:"latency_ms,omitempty"`
}

type FetchServiceDataIn struct {
	Service string
	Path    string
}

type MuxRouteInput struct {
	AppName string
	// Forward and Reverse are caller-supplied hop lists for AddMuxRoute, shaped as
	// 'cli route calc' emits. Empty for RemoveMuxRoute.
	Forward []routing.Hop
	Reverse []routing.Hop
	// TransportID identifies the leg to remove; unused by AddMuxRoute.
	TransportID uuid.UUID
	// Target is the total leg count for GrowMuxRoute and MinHops the hop floor for added legs.
	// Add and RemoveMuxRoute ignore both.
	Target  int
	MinHops int
	// Legs is the relative leg count to add for GrowMuxFromPool, unlike the absolute Target.
	Legs int
	// SrcPort picks among an app's concurrent route groups. Zero auto-picks if exactly one is
	// active and errors otherwise.
	SrcPort uint16
}

// MuxDirectionInput carries the app-scoped manual direction pin for
// SetMuxDirection: Mode is "auto" (release), "default" or "flipped".
type MuxDirectionInput struct {
	AppName string
	Mode    string
}

type FilterServersIn struct {
	Version string
	Country string
}

type DeregisterServiceIn struct {
	PKs         []cipher.PubKey
	ServiceType string
}

// SkychatPasswordChangeIn carries old and new skychat password, shaped like
// usermanager.ChangePassword.
type SkychatPasswordChangeIn struct {
	OldPassword string
	NewPassword string
}

type ConnectIn struct {
	// Network selects the underlying transport for the reverse proxy.
	// "skynet" (default; empty string treated as skynet) or "dmsg".
	Network    string
	RemotePK   cipher.PubKey
	RemotePort int
	LocalPort  int
	// Shared opens the local port to the local network. An older visor ignores it and
	// always does.
	Shared bool
}

// UDPForwardIn is the argument for DialUDPForward (#2607): dial a remote
// forwarded_ports.udp service and bridge it to a local UDP socket.
type UDPForwardIn struct {
	RemotePK   cipher.PubKey
	RemotePort int
	LocalPort  int
}

type StopAllPingsOut struct {
	Stopped int
	Errors  []string
}

type DialDmsgPingViaServerIn struct {
	PK       cipher.PubKey
	ServerPK cipher.PubKey
}

type SetEmbeddedProxyEnabledRequest struct {
	Kind   string
	Enable bool
}

type SetEmbeddedProxyUpstreamRequest struct {
	Kind string
	Addr string // upstream SOCKS5 address, "" to clear
}

type SetEmbeddedProxyBindRequest struct {
	Kind string
	Addr string // SOCKS5 bind host, "" = loopback
}

type DmsgProbeRequest struct {
	PK   cipher.PubKey
	Port uint16
}

// DmsgProbeViaServerRequest is the argument for the DmsgProbeViaServer RPC.
type DmsgProbeViaServerRequest struct {
	PK       cipher.PubKey
	Port     uint16
	ServerPK cipher.PubKey
}

type TPSAddTransportIn struct {
	TargetPK cipher.PubKey
	RemotePK cipher.PubKey
	TpType   string
}

type TPSRemoveTransportIn struct {
	TargetPK cipher.PubKey
	TpID     uuid.UUID
}

type TPSExternalAddTransportIn struct {
	TPSPK    cipher.PubKey
	TargetPK cipher.PubKey
	RemotePK cipher.PubKey
	TpType   string
}

type TPSExternalGetTransportsIn struct {
	TPSPK    cipher.PubKey
	TargetPK cipher.PubKey
}

// HypervisorPasswordChangeIn carries old and new password of the hypervisor "admin" account.
type HypervisorPasswordChangeIn struct {
	OldPassword string
	NewPassword string
}

type TransportRPCCallRequest struct {
	RemotePK cipher.PubKey   `json:"remote_pk"`
	Method   string          `json:"method"`
	Args     json.RawMessage `json:"args,omitempty"` // JSON-encoded RPC arguments
}

type HVAppArgs struct {
	PK      cipher.PubKey
	AppName string
}

type HVAddAppArgs struct {
	PK         cipher.PubKey
	AppName    string
	BinaryName string
}

type HVMinHopsArgs struct {
	PK   cipher.PubKey
	Hops uint16
}

type HVRewardArgs struct {
	PK   cipher.PubKey
	Addr string
}

type HVTransportArgs struct {
	PK  cipher.PubKey
	TID uuid.UUID
}

type HVRoutingRuleArgs struct {
	PK  cipher.PubKey
	Key routing.RouteID
}

type HVAddTransportArgs struct {
	PK      cipher.PubKey
	Remote  cipher.PubKey
	TpType  string
	Label   string
	Timeout time.Duration
}

type HVAutoconnectArgs struct {
	PK     cipher.PubKey
	Enable bool
}

type HVCalcRoutesArgs struct {
	PK     cipher.PubKey
	Enable bool
}

type HVDmsgSessionsArgs struct {
	PK    cipher.PubKey
	Count int
}

type HVLogsArgs struct {
	PK      cipher.PubKey
	Since   time.Time
	AppName string
}

type HVAutostartArgs struct {
	PK        cipher.PubKey
	AppName   string
	Autostart bool
}

type HVProxyArgs struct {
	PK     cipher.PubKey
	Kind   string // "dmsg" or "skynet"
	Enable bool
	Addr   string // SOCKS5 upstream
}

type HVTCPPortArgs struct {
	PK   cipher.PubKey
	Port int
}

type HVForwardedPortArgs struct {
	PK   cipher.PubKey
	Port ForwardedPort
}

// SkychatHTTPIn is one request to the local skychat app. Path is the part
// after the app's root, such as "history".
type SkychatHTTPIn struct {
	Method  string
	Path    string
	Query   string
	Headers map[string][]string
	Body    []byte
}

// SkychatHTTPOut is skychat's buffered response.
type SkychatHTTPOut struct {
	Status  int
	Headers map[string][]string
	Body    []byte
}
