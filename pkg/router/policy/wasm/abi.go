// Package wasm pkg/router/policy/wasm/abi.go c2-net-routing
//
// JSON wire types of the WASM policy ABI, flat structs so the TinyGo guest avoids the policy
// package's dependencies.
package wasm

// LegInfoWire mirrors policy.LegInfo as a JSON wire type.
type LegInfoWire struct {
	Index       int      `json:"index"`
	Kind        string   `json:"kind"`
	TransportID string   `json:"transport_id,omitempty"`
	LatencyMs   int      `json:"latency_ms"`
	Alive       bool     `json:"alive"`
	Standby     bool     `json:"standby,omitempty"`
	Direct      bool     `json:"direct,omitempty"`
	Flipped     bool     `json:"flipped,omitempty"`
	SentBytes   uint64   `json:"sent_bytes,omitempty"`
	RecvBytes   uint64   `json:"recv_bytes,omitempty"`
	Retransmits uint64   `json:"retransmits,omitempty"`
	Hops        []string `json:"hops,omitempty"`
}

// LegChangeWire mirrors policy.LegChange as a JSON wire type.
type LegChangeWire struct {
	Event    string `json:"event"`
	LegIndex int    `json:"leg_index"`
}

// CandidateWire mirrors policy.Candidate. Keep its fields in sync with Starlark's.
type CandidateWire struct {
	Hops           []string `json:"hops"`
	HopsGeo        []string `json:"hops_geo"`
	EstLatencyMs   int      `json:"est_latency_ms"`
	TransportKinds []string `json:"transport_kinds"`
}

// RoutingContextWire mirrors policy.RoutingContext, with time as NowUnixNano.
type RoutingContextWire struct {
	App               string            `json:"app"`
	PeerPK            string            `json:"peer_pk"`
	Port              uint16            `json:"port"`
	LocalPort         uint16            `json:"local_port,omitempty"`
	NowUnixNano       int64             `json:"now_unix_nano"`
	CLIOverrides      map[string]string `json:"cli_overrides"`
	DirectDial        bool              `json:"is_direct_dial"`
	TransportKind     string            `json:"transport_kind"`
	ReverseCandidates []CandidateWire   `json:"reverse_candidates"`
}

// DecideInputWire is the input of decide_route, the context and forward candidates.
type DecideInputWire struct {
	Ctx        RoutingContextWire `json:"ctx"`
	Candidates []CandidateWire    `json:"candidates"`
	// Preset names the active preset for the bundle to dispatch on. Single-preset modules ignore
	// it.
	Preset string `json:"preset,omitempty"`
	// AdaptCap, AdaptRevActive and AdaptStandbyMax pass the host's widths into the guest
	// (#4325). Zero means unset.
	AdaptCap        int `json:"adapt_cap,omitempty"`
	AdaptRevActive  int `json:"adapt_rev_active,omitempty"`
	AdaptStandbyMax int `json:"adapt_standby_max,omitempty"`
}

// LegChangeInputWire is the input of on_leg_change.
type LegChangeInputWire struct {
	Ctx    RoutingContextWire `json:"ctx"`
	Legs   []LegInfoWire      `json:"legs"`
	Change LegChangeWire      `json:"change"`
	// Preset — see DecideInputWire.Preset.
	Preset string `json:"preset,omitempty"`
	// AdaptCap / AdaptRevActive / AdaptStandbyMax — see DecideInputWire.
	AdaptCap        int `json:"adapt_cap,omitempty"`
	AdaptRevActive  int `json:"adapt_rev_active,omitempty"`
	AdaptStandbyMax int `json:"adapt_standby_max,omitempty"`
}

// RouteSpecWire mirrors policy.RouteSpec, with zero meaning no override.
type RouteSpecWire struct {
	Chosen                  *CandidateWire `json:"chosen,omitempty"`
	ReverseChosen           *CandidateWire `json:"reverse_chosen,omitempty"`
	Mux                     int            `json:"mux,omitempty"`
	ForwardMux              int            `json:"forward_mux,omitempty"`
	ReverseMux              int            `json:"reverse_mux,omitempty"`
	MinHops                 int            `json:"min_hops,omitempty"`
	ForwardMinHops          int            `json:"forward_min_hops,omitempty"`
	ReverseMinHops          int            `json:"reverse_min_hops,omitempty"`
	Fallback                string         `json:"fallback,omitempty"`
	Distribution            string         `json:"distribution,omitempty"`
	RotationIntervalSeconds int            `json:"rotation_interval_seconds,omitempty"`
}

// TickInputWire is the input of on_tick.
type TickInputWire struct {
	Ctx  RoutingContextWire `json:"ctx"`
	Legs []LegInfoWire      `json:"legs"`
	// Preset — see DecideInputWire.Preset.
	Preset string `json:"preset,omitempty"`
	// AdaptCap / AdaptRevActive / AdaptStandbyMax — see DecideInputWire.
	AdaptCap        int `json:"adapt_cap,omitempty"`
	AdaptRevActive  int `json:"adapt_rev_active,omitempty"`
	AdaptStandbyMax int `json:"adapt_standby_max,omitempty"`
}

// RotationActionWire mirrors policy.RotationAction. DropLegs indices are not stable across
// ticks.
type RotationActionWire struct {
	DropLegs           []int    `json:"drop_legs,omitempty"`
	AddLeg             bool     `json:"add_leg,omitempty"`
	ExcludeHops        []string `json:"exclude_hops,omitempty"`
	DemoteToStandby    []int    `json:"demote_to_standby,omitempty"`
	PromoteFromStandby []int    `json:"promote_from_standby,omitempty"`
	AddForwardLeg      bool     `json:"add_forward_leg,omitempty"`
}
