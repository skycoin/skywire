// Package router pkg/router/dial_hook.go c2-net-routing
//
// Optional DialHook that routing policy uses to adjust or refuse each dial. A nil hook
// changes nothing, and a BeforeDial error is ignored so a bad policy cannot break dialing.
package router

import (
	"context"
	"errors"
	"strconv"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// DialHook adjusts a dial before route setup. It is an interface so pkg/router stays free of
// Starlark.
type DialHook interface {
	// BeforeDial runs synchronously before the route-finder query, so it must be quick (default
	// budget 50ms). A zero adjustment and nil error mean no override.
	BeforeDial(ctx context.Context, info DialInfo) (DialAdjustment, error)
}

// DialInfo summarizes the dial, flat so the hook stays decoupled from DialOptions.
type DialInfo struct {
	AppName string
	PeerPK  cipher.PubKey
	LPort   routing.Port
	RPort   routing.Port

	// CLIOverrides holds the non-zero caller-set DialOptions in snake_case, captured before the
	// policy adjusts them.
	CLIOverrides map[string]string

	// DirectDial is true for the direct-transport dial path, not DialRoutes or PingRoute.
	// Starlark sees it as ctx.is_direct_dial.
	DirectDial bool

	// TransportKind is the direct dial's network type, empty for overlay dials. Starlark sees it
	// as ctx.transport_kind.
	TransportKind string
}

// DialAdjustment is the hook's result. Zero fields mean no change, and Fallback "drop"
// refuses the dial.
type DialAdjustment struct {
	// MuxRoutes, when > 0, overrides DialOptions.MuxRoutes for
	// this dial.
	MuxRoutes int

	// ForwardMuxRoutes and ReverseMuxRoutes are per-direction overrides for asymmetric mux. Zero
	// falls back to MuxRoutes.
	ForwardMuxRoutes int
	ReverseMuxRoutes int

	// MinHops, when > 0, overrides DialOptions.MinHops for this
	// dial.
	MinHops int

	// ForwardMinHops and ReverseMinHops are per-direction
	// overrides for MinHops. Zero falls back to MinHops.
	ForwardMinHops int
	ReverseMinHops int

	// Fallback "drop" refuses with ErrDialPolicyDropped. "direct" forces the direct transport
	// and fails if none exists. Other values are ignored.
	Fallback string

	// Distribution overrides the route group's mux strategy unless its Mode is
	// DistributionUnset.
	Distribution DistributionConfig

	// RotationIntervalSeconds, when > 0, runs the policy's on_tick rotation every N seconds.
	// Zero disables it.
	RotationIntervalSeconds int

	// AvoidDirect skips the direct transport and uses route setup. The policy layer sets it when
	// a script asks for min_hops >= 2.
	AvoidDirect bool
}

// ErrPolicyAvoidDirect forces the overlay path. tryDirectDial treats it as any direct-dial
// failure and falls through.
var ErrPolicyAvoidDirect = errors.New("routing policy: avoid direct transport, use overlay")

// DistributionConfig sets per-packet leg selection for a mux route group. The zero value
// keeps the visor's muxMode. See pkg/router/policy/distribution.go.
type DistributionConfig struct {
	// Mode selects the per-packet algorithm. DistributionUnset
	// means "no override."
	Mode DistributionMode

	// Weights are for DistributionWeighted, one per leg, and are normalized into a schedule.
	Weights []float64

	// SizeThreshold is for DistributionSizeThreshold. Larger packets go to leg 0, assumed the
	// widest, and the rest round-robin.
	SizeThreshold int

	// DSCPThreshold is for DistributionDSCPPriority. DSCP >= it takes leg 0, e.g. 0x2E (EF).
	DSCPThreshold int
}

// DistributionMode is a per-packet distribution strategy, named as in the Starlark
// descriptor.
type DistributionMode int

const (
	// DistributionUnset means no override, so the visor-wide muxMode applies.
	DistributionUnset DistributionMode = iota
	// DistributionRoundRobin spreads packets evenly, ignoring latency, like WeightModeEqual.
	DistributionRoundRobin
	// DistributionAuto picks WeightModeAuto explicitly, overriding a global Equal mode.
	DistributionAuto
	// DistributionWeighted uses the operator-supplied fractional
	// weights in Weights[]. Length must match the leg count.
	DistributionWeighted
	// DistributionSizeThreshold sends packets larger than SizeThreshold on leg 0 and
	// round-robins the rest.
	DistributionSizeThreshold
	// DistributionSticky5Tuple pins each IPv4 5-tuple flow to one leg, to avoid TCP reordering.
	// Non-IPv4 payloads are hashed by prefix.
	DistributionSticky5Tuple
	// DistributionLatencyAdaptive picks the lowest-latency leg for every packet, so an RTT spike
	// moves traffic at once.
	DistributionLatencyAdaptive
	// DistributionDSCPPriority sends IPv4 packets with DSCP >= the threshold on leg 0 and
	// round-robins the rest.
	DistributionDSCPPriority
	// DistributionCapacity weights legs by recent throughput with an exploration floor. It is
	// the adaptive default's bulk-spread mode.
	DistributionCapacity
	// DistributionECF is Earliest-Completion-First (router.WeightModeECF). It uses a slower leg
	// only when that delivers sooner than the fast leg's backlog drains.
	DistributionECF
	// DistributionOTIAS (router.WeightModeOTIAS) assigns each frame to the leg with the soonest
	// estimated arrival and lets the reorder buffer restore order.
	DistributionOTIAS
	// DistributionSTMS (router.WeightModeSTMS) keeps the stream head on the fast leg and slides
	// later data to slower legs, without ECF's hold-back.
	DistributionSTMS
)

// LegChangeHook fires synchronously when the mux leg set changes, so it must be quick. An
// unset Mode in the result keeps the current distribution.
type LegChangeHook interface {
	OnLegChange(info DialInfo, legs []LegInfo, change LegChange) DistributionConfig
}

// LegInfo describes one mux leg. LatencyMs is 0 when unknown.
type LegInfo struct {
	Index int
	Kind  string
	// TransportID is the transport's stable UUID. Unlike Index it does not shift, so on_tick can
	// key per-leg state by it. Empty for a nil slot.
	TransportID string
	LatencyMs   int
	Alive       bool
	// Standby is a warm standby leg, kept alive but not selected for sending. See
	// docs/warm_standby_legs_rfc.md.
	Standby bool
	// Direct marks the one-hop forward-only leg of a unidirectional group. It is always false
	// for a symmetric group.
	Direct bool
	// Flipped is the group's unidirectional flip state. Download uses the legs where
	// Direct == Flipped. Always false for a symmetric group.
	Flipped bool
	// SentBytes and RecvBytes are the transport's cumulative payload counters.
	SentBytes uint64
	RecvBytes uint64
	// Retransmits counts SACK retransmits on this leg. A high ratio to traffic marks it lossy.
	Retransmits uint64
	// Hops is the leg's forward intermediate PKs, endpoints excluded. Empty for a direct leg.
	Hops []string
}

// LegChange is the mutation behind OnLegChange. LegIndex is the new index for "added" and
// the last known one for "dropped".
type LegChange struct {
	Event    string
	LegIndex int
}

// RotationAction is on_tick's result, dropping legs and optionally adding one that avoids
// ExcludeHops. The zero value does nothing.
type RotationAction struct {
	// DropLegs lists leg indices from this tick only, since the slice compacts when a leg
	// closes.
	DropLegs []int

	// AddLeg requests one more aux forward leg with ExcludeHops
	// as the disjoint-intermediate filter.
	AddLeg      bool
	ExcludeHops []string

	// DemoteToStandby and PromoteFromStandby move legs without teardown, using this tick's
	// indices. They apply before DropLegs. See docs/warm_standby_legs_rfc.md.
	DemoteToStandby    []int
	PromoteFromStandby []int

	// AddForwardLeg requests one more forward-only leg, adding upload capacity only.
	// ExcludeHops applies to it.
	AddForwardLeg bool
}

// RotationHook lets policy change an active route group's legs periodically without
// re-dialing the group.
type RotationHook interface {
	OnTick(info DialInfo, legs []LegInfo) RotationAction
}

// SelfHealTargeter is optional on a RotationHook and overrides the self-heal degree each
// tick, as the adaptive pool is tunable live. ok=false keeps the dial-time target.
type SelfHealTargeter interface {
	SelfHealTarget() (target int, ok bool)
}

// String returns the stable log label for a DistributionMode.
func (m DistributionMode) String() string {
	switch m {
	case DistributionUnset:
		return "unset"
	case DistributionRoundRobin:
		return "round-robin"
	case DistributionAuto:
		return "auto"
	case DistributionWeighted:
		return "weighted"
	case DistributionSizeThreshold:
		return "size-threshold"
	case DistributionSticky5Tuple:
		return "sticky:5tuple"
	case DistributionLatencyAdaptive:
		return "latency-adaptive"
	case DistributionDSCPPriority:
		return "dscp-priority"
	case DistributionCapacity:
		return "capacity"
	case DistributionECF:
		return "ecf"
	case DistributionOTIAS:
		return "otias"
	case DistributionSTMS:
		return "stms"
	}
	return "unknown"
}

// buildCLIOverrides snapshots non-zero DialOptions as snake_case strings. Call it before
// BeforeDial so the script sees the operator's inputs.
func buildCLIOverrides(opts *DialOptions) map[string]string {
	if opts == nil {
		return nil
	}
	out := make(map[string]string, 6)
	if opts.MuxRoutes > 0 {
		out["mux_routes"] = strconv.Itoa(opts.MuxRoutes)
	}
	if opts.MinHops > 0 {
		out["min_hops"] = strconv.Itoa(opts.MinHops)
	}
	if opts.ForwardMuxRoutes > 0 {
		out["forward_mux_routes"] = strconv.Itoa(opts.ForwardMuxRoutes)
	}
	if opts.ReverseMuxRoutes > 0 {
		out["reverse_mux_routes"] = strconv.Itoa(opts.ReverseMuxRoutes)
	}
	if opts.ForwardMinHops > 0 {
		out["forward_min_hops"] = strconv.Itoa(opts.ForwardMinHops)
	}
	if opts.ReverseMinHops > 0 {
		out["reverse_min_hops"] = strconv.Itoa(opts.ReverseMinHops)
	}
	if opts.UseExistingTpOnly {
		out["use_existing_tp_only"] = "true"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// applyAdjustment applies the hook's non-zero fields to opts and returns
// ErrDialPolicyDropped on "drop".
func applyAdjustment(opts *DialOptions, adj DialAdjustment) error {
	if adj.Fallback == "drop" {
		return ErrDialPolicyDropped
	}
	if adj.Fallback == "direct" {
		// "direct" forces the existing transport, and the dial fails if there is none.
		opts.UseExistingTpOnly = true
		opts.MinHops = 1
		// MuxRoutes is meaningless for a direct dial, so clear it.
		opts.MuxRoutes = 0
		opts.ForwardMuxRoutes = 0
		opts.ReverseMuxRoutes = 0
		return nil
	}
	if adj.MuxRoutes > 0 {
		opts.MuxRoutes = adj.MuxRoutes
	}
	if adj.ForwardMuxRoutes > 0 {
		opts.ForwardMuxRoutes = adj.ForwardMuxRoutes
	}
	if adj.ReverseMuxRoutes > 0 {
		opts.ReverseMuxRoutes = adj.ReverseMuxRoutes
	}
	if adj.MinHops > 0 {
		opts.MinHops = adj.MinHops
	}
	if adj.ForwardMinHops > 0 {
		opts.ForwardMinHops = adj.ForwardMinHops
	}
	if adj.ReverseMinHops > 0 {
		opts.ReverseMinHops = adj.ReverseMinHops
	}
	if adj.Distribution.Mode != DistributionUnset {
		opts.Distribution = adj.Distribution
	}
	if adj.RotationIntervalSeconds > 0 {
		opts.RotationIntervalSeconds = adj.RotationIntervalSeconds
	}
	return nil
}

// RouteSelectingHook is an optional DialHook interface that picks among route-finder
// candidates. SelectRoute runs after BeforeDial and the route-finder.
type RouteSelectingHook interface {
	DialHook
	// SelectRoute runs before route setup. It returns an index per direction or -1 to defer, and
	// Drop refuses the dial with ErrDialPolicyDropped.
	SelectRoute(ctx context.Context, info DialInfo, forward, reverse []CandidateInfo) (RouteSelection, error)
}

// CandidateInfo describes one route candidate. The hook does any further enrichment such as
// geo lookup.
type CandidateInfo struct {
	// Hops is the intermediate PKs (hex), endpoints excluded. Empty for a direct transport.
	Hops []string

	// EstLatencyMs sums per-hop latencies in ms. Zero means unknown, not fast.
	EstLatencyMs int
}

// RouteSelection is SelectRoute's result. Chosen -1 means the router picks, Drop refuses the
// dial, and an unset Distribution keeps BeforeDial's.
type RouteSelection struct {
	// Chosen is the forward-direction index into the forward
	// candidates slice passed to SelectRoute, or -1 to defer.
	Chosen int
	// ReverseChosen indexes the reverse candidates, or -1 to let the router pick. It is
	// independent of Chosen.
	ReverseChosen int
	Drop          bool
	Distribution  DistributionConfig
}
