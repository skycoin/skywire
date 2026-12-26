// Package policy pkg/router/policy/types.go c2-net-routing
//
// Per-dial routing policy (RFC #2882, docs/routing_policy_rfc.md). The policy is optional,
// and failures fall back to the router's default.
package policy

import (
	"time"
)

// RoutingContext is the per-dial script input, dial parameters plus cheap visor state.
type RoutingContext struct {
	// App is the name of the app dialing, such as "vpn-client".
	App string

	// PeerPK is the destination visor's public key (66-hex-char).
	PeerPK string

	// Port is the routing port being dialed on the remote.
	Port uint16

	// LocalPort names the route group with PeerPK and Port, for per-group on_tick state. Zero in
	// decide_route.
	LocalPort uint16

	// Now is the invocation time in the operator's timezone, injectable through Clock.
	Now time.Time

	// CLIOverrides holds flags passed on the CLI, empty for launched apps.
	CLIOverrides map[string]string

	// DirectDial marks a dial over an existing direct transport, where mux does nothing.
	// Starlark sees ctx.is_direct_dial.
	DirectDial bool

	// TransportKind is the direct transport's type when DirectDial is true, ctx.transport_kind
	// in Starlark.
	TransportKind string

	// ReverseCandidates is ctx.reverse_candidates in SelectRoute. Empty in BeforeDial and for
	// symmetric queries.
	ReverseCandidates []Candidate
}

// Candidate is one possible route the policy may choose.
type Candidate struct {
	// Hops is the intermediate PKs, endpoints excluded. Empty means a direct transport.
	Hops []string

	// HopsGeo is the country code of each hop, "??" if unknown.
	HopsGeo []string

	// EstLatencyMs is the estimated RTT of the route. Zero means unknown, not fast.
	EstLatencyMs int

	// TransportKinds is the set of transport types along the route.
	TransportKinds []string
}

// RouteSpec is the policy's return value.
type RouteSpec struct {
	// Chosen is the picked forward candidate. Nil means the built-in default.
	Chosen *Candidate

	// ReverseChosen is the picked reverse candidate. Nil lets the router pick by latency.
	ReverseChosen *Candidate

	// Mux is the number of parallel legs, 0 or 1 meaning one route, capped at the disjoint
	// candidates. ForwardMux and ReverseMux override it.
	Mux int

	// ForwardMux and ReverseMux override Mux per direction. Zero falls back to Mux.
	ForwardMux int
	ReverseMux int

	// MinHops is the minimum intermediate count, a hint to the router.
	MinHops int

	// ForwardMinHops and ReverseMinHops override MinHops per direction. Zero falls back to it.
	ForwardMinHops int
	ReverseMinHops int

	// Fallback applies when Chosen is nil or rejected. "drop" fails the dial, "direct" forces
	// the direct transport, and anything else is the default.
	Fallback string

	// Distribution is the per-packet distribution descriptor, such as "weighted: a,b,c" or
	// "size-threshold:N". Empty is round-robin.
	Distribution string

	// RotationIntervalSeconds, when > 0, runs on_tick every N seconds. It is fixed at dial time.
	RotationIntervalSeconds int
}

// RotationAction is on_tick's result. DropLegs indices are only valid for this tick, drops
// apply before adds, and AddLeg is best effort.
type RotationAction struct {
	DropLegs    []int
	AddLeg      bool
	ExcludeHops []string
	// DemoteToStandby and PromoteFromStandby move legs without teardown. See
	// docs/warm_standby_legs_rfc.md.
	DemoteToStandby    []int
	PromoteFromStandby []int
	// AddForwardLeg requests one more forward-only leg, adding upload capacity only.
	AddForwardLeg bool
}
