// Package visorapi pkg/visor/visorapi/routing.go c3-vis-core
package visorapi

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
)

// RouterSettings bundles the visor-wide router knobs for the UI's "Router Settings" panel,
// matching the CLI flags in one round trip.
type RouterSettings struct {
	ForceLocalRoutes bool   `json:"force_local_routes"`
	ExistingTPOnly   bool   `json:"existing_tp_only"`
	MinHops          uint16 `json:"min_hops"`
	// TransportPreference is the type priority. On PUT nil keeps it, [] restores the default.
	// It survives restarts but not a config regen.
	TransportPreference []string `json:"transport_preference,omitempty"`

	// Mux send-window shape and adaptive park hold (router/settings.go). Zero means unchanged
	// on PUT. windowRefreshInterval is omitted, as changing it live needs new locking.
	EcfMaxWindowBytes int64         `json:"ecf_max_window_bytes,omitempty"`
	EcfMinWindowBytes int64         `json:"ecf_min_window_bytes,omitempty"`
	EcfWindowMargin   float64       `json:"ecf_window_margin,omitempty"`
	SendWindowWaitMax time.Duration `json:"send_window_wait_max,omitempty"`
	LegParkMinHold    time.Duration `json:"leg_park_min_hold,omitempty"`

	// The dead-route exclusion window and its ceiling, live from
	// pkg/router/settings.go with the same zero-means-unchanged rule.
	DeadRouteHold    time.Duration `json:"dead_route_hold,omitempty"`
	DeadRouteHoldMax time.Duration `json:"dead_route_hold_max,omitempty"`

	// Shared-bottleneck sample count per verdict and minimum spacing between per-SACK samples
	// for a leg. Zero means unchanged.
	SBDMinSamples     int           `json:"sbd_min_samples,omitempty"`
	SBDSampleInterval time.Duration `json:"sbd_sample_interval,omitempty"`

	// Park trial terms: hold before re-reading goodput, the loss fraction that undoes it, and
	// the first exemption window. Zero means unchanged.
	SBDTrialWindow time.Duration `json:"sbd_trial_window,omitempty"`
	SBDTrialLoss   float64       `json:"sbd_trial_loss,omitempty"`
	SBDBackoff     time.Duration `json:"sbd_backoff,omitempty"`

	// SBDMinEvidenceRate is the delivered bytes/sec a group needs before a shared-bottleneck
	// ruling may park a leg. Zero means unchanged.
	SBDMinEvidenceRate int64 `json:"sbd_min_evidence_rate,omitempty"`

	// ForwardSpill lets a forward frame leave a full leg. Off by default because spilling across
	// skewed legs collapsed uploads. Tri-state on PUT, nil leaves it.
	ForwardSpill *bool `json:"forward_spill,omitempty"`

	// ForwardSwitchMargin is how much lower a challenger must measure, twice in a row, to take
	// the forward direction (0.2 = 20%). Zero means unchanged.
	ForwardSwitchMargin float64 `json:"forward_switch_margin,omitempty"`

	// LegStarveRatio is how far over the best leg's delay a leg is cut to a LegProbeBytes probe
	// per window. Zero means unchanged, very large disables.
	LegStarveRatio float64 `json:"leg_starve_ratio,omitempty"`
	LegProbeBytes  int64   `json:"leg_probe_bytes,omitempty"`

	// SBDDemote gates demotion in shared-bottleneck detection. False (default) only records
	// sbd_ruling events. Tri-state on PUT, nil leaves it.
	SBDDemote *bool `json:"sbd_demote,omitempty"`

	// MuxFEC advertises FEC on mux route groups created from now on; unlike
	// the rest it is a tri-state on PUT, see SetRouterSettings.
	MuxFEC *bool `json:"mux_fec,omitempty"`

	// Knobs maps catalog names to values. PUT applies only the named ones, GET returns all so a
	// bench can save and restore them.
	Knobs map[string]string `json:"knobs,omitempty"`

	// KnobApp scopes a PUT's Knobs to the route groups owned by one app rather
	// than the whole visor. Empty is the visor-wide set.
	KnobApp string `json:"knob_app,omitempty"`

	// KnobReset restores compiled defaults and drops per-app overrides before Knobs applies.
	// With KnobApp set it drops only that app's overrides.
	KnobReset bool `json:"knob_reset,omitempty"`

	// KnobState is each knob's live value, default, whether set and what the config holds (GET
	// only).
	KnobState []RouterKnob `json:"knob_state,omitempty"`

	// AppKnobs is every app's override map on GET, app name to knob map.
	AppKnobs map[string]map[string]string `json:"app_knobs,omitempty"`
}

// RouterKnob is one row of RouterSettings.KnobState.
type RouterKnob struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Value is the live value, formatted the way `route settings` takes it back.
	Value string `json:"value"`
	// Default is what the binary compiled with.
	Default string `json:"default"`
	// Set reports an explicit set, as opposed to a value that merely equals the
	// default.
	Set bool `json:"set"`
	// Persisted is the config's value, empty when none. If it differs from Value, the next
	// restart changes the knob.
	Persisted string `json:"persisted,omitempty"`
	Doc       string `json:"doc,omitempty"`
}

// RouterDialSettings are the dial-time router knobs. On a set, zero means unchanged, and
// ClearPreferPKs clears the list since the wire cannot tell nil from empty.
type RouterDialSettings struct {
	UnknownLatencyCostMs float64  `json:"unknown_latency_cost_ms"`
	UnknownHopPenaltyMs  float64  `json:"unknown_hop_penalty_ms"`
	TypePriorScale       float64  `json:"type_prior_scale"`
	ThroughputPriorScale float64  `json:"throughput_prior_scale"`
	RouteCandidates      int      `json:"route_candidates"`
	MuxRouteHeadroom     int      `json:"mux_route_headroom"`
	ForegroundMux        int      `json:"foreground_mux"`
	TunnelLegs           int      `json:"tunnel_legs"`
	DeadRouteYoungAgeMs  int64    `json:"dead_route_young_age_ms"`
	WarmPlanTTLMs        int64    `json:"warm_plan_ttl_ms"`
	WarmPlanBucketCap    int      `json:"warm_plan_bucket_cap"`
	PreferPKs            []string `json:"prefer_pks,omitempty"`
	ClearPreferPKs       bool     `json:"clear_prefer_pks,omitempty"`
	// TypePriorScaleSet and ThroughputPriorScaleSet mark the multipliers as given, since 0
	// drops the term and is meaningful.
	TypePriorScaleSet       bool `json:"type_prior_scale_set,omitempty"`
	ThroughputPriorScaleSet bool `json:"throughput_prior_scale_set,omitempty"`
	// TunnelLegsSet tells "set tunnel legs to 0" (no widening) apart from "leave it".
	TunnelLegsSet bool `json:"tunnel_legs_set,omitempty"`
}

// MuxWeightsInput is the argument of SetMuxWeights, ClearMuxWeights and MuxWeights, with
// weights keyed by first-hop transport ID as `mux info` prints it.
type MuxWeightsInput struct {
	AppName string
	RGPort  uint16
	Weights map[string]float64
}

// MuxRehomeInput is the argument of RehomeTunnelLeg: app, the active tunnel to gain a leg
// and the standby one. Ports are dst_port from `proxy mux info`.
type MuxRehomeInput struct {
	AppName     string
	TargetPort  uint16
	StandbyPort uint16
}

// GetRouterDialSettings implements API.
func (rc *rpcClient) GetRouterDialSettings() (RouterDialSettings, error) {
	var out RouterDialSettings
	if err := rc.Call("GetRouterDialSettings", &struct{}{}, &out); err != nil {
		return RouterDialSettings{}, err
	}
	return out, nil
}

// SetRouterDialSettings implements API.
func (rc *rpcClient) SetRouterDialSettings(s RouterDialSettings) error {
	return rc.Call("SetRouterDialSettings", &s, &struct{}{})
}

// SetMuxWeights implements API.
func (rc *rpcClient) SetMuxWeights(appName string, weights map[string]float64, rgPort uint16) (router.MuxWeightsView, error) {
	var out router.MuxWeightsView
	err := rc.Call("SetMuxWeights", &MuxWeightsInput{AppName: appName, RGPort: rgPort, Weights: weights}, &out)
	return out, err
}

// ClearMuxWeights implements API.
func (rc *rpcClient) ClearMuxWeights(appName string, rgPort uint16) (router.MuxWeightsView, error) {
	var out router.MuxWeightsView
	err := rc.Call("ClearMuxWeights", &MuxWeightsInput{AppName: appName, RGPort: rgPort}, &out)
	return out, err
}

// MuxWeights implements API.
func (rc *rpcClient) MuxWeights(appName string, rgPort uint16) (router.MuxWeightsView, error) {
	var out router.MuxWeightsView
	err := rc.Call("MuxWeights", &MuxWeightsInput{AppName: appName, RGPort: rgPort}, &out)
	return out, err
}

// AddMuxRouteForward implements API.
func (rc *rpcClient) AddMuxRouteForward(appName string, fwd, rev []routing.Hop, rgPort uint16) error {
	return rc.Call("AddMuxRouteForward", &MuxRouteInput{
		AppName: appName, Forward: fwd, Reverse: rev, SrcPort: rgPort,
	}, &struct{}{})
}

// RehomeTunnelLeg implements API.
func (rc *rpcClient) RehomeTunnelLeg(appName string, targetPort, standbyPort uint16) error {
	return rc.Call("RehomeTunnelLeg", &MuxRehomeInput{
		AppName: appName, TargetPort: targetPort, StandbyPort: standbyPort,
	}, &struct{}{})
}

// RouteGroupMuxNegotiated implements API.
func (rc *rpcClient) RouteGroupMuxNegotiated(appName string) ([]router.MuxNegotiated, error) {
	var out []router.MuxNegotiated
	err := rc.Call("RouteGroupMuxNegotiated", &appName, &out)
	return out, err
}

func (*mockRPCClient) GetRouterDialSettings() (RouterDialSettings, error) {
	return RouterDialSettings{}, nil
}

func (*mockRPCClient) SetRouterDialSettings(RouterDialSettings) error { return nil }

func (*mockRPCClient) SetMuxWeights(string, map[string]float64, uint16) (router.MuxWeightsView, error) {
	return router.MuxWeightsView{}, nil
}

func (*mockRPCClient) ClearMuxWeights(string, uint16) (router.MuxWeightsView, error) {
	return router.MuxWeightsView{}, nil
}

func (*mockRPCClient) MuxWeights(string, uint16) (router.MuxWeightsView, error) {
	return router.MuxWeightsView{}, nil
}

func (*mockRPCClient) AddMuxRouteForward(string, []routing.Hop, []routing.Hop, uint16) error {
	return nil
}

func (*mockRPCClient) RouteGroupMuxNegotiated(string) ([]router.MuxNegotiated, error) {
	return nil, nil
}

func (*mockRPCClient) RehomeTunnelLeg(string, uint16, uint16) error { return nil }

// RoutingPolicyInfo describes one installed engine for the UI.
type RoutingPolicyInfo struct {
	// Source is the path or inline marker the engine was
	// constructed from — file path, "<inline>", or "<noop>".
	Source string `json:"source"`

	// Active reports whether an evaluator is currently loaded
	// (false on a noop / failed-to-load engine).
	Active bool `json:"active"`

	// Backend is "skylark" or "wasm" from the file extension (inline is skylark), empty when
	// Source is "<noop>" or "<inline>".
	Backend string `json:"backend,omitempty"`
}

// RoutingPoliciesSummary is returned by /visors/{pk}/routing-policies. Default may be nil,
// and PerApp is empty, not nil, so JSON gives {}.
type RoutingPoliciesSummary struct {
	Default *RoutingPolicyInfo            `json:"default,omitempty"`
	PerApp  map[string]*RoutingPolicyInfo `json:"per_app"`
}

type LANDmsgServerInfo struct {
	Enabled       bool          `json:"enabled"`
	PK            cipher.PubKey `json:"pk,omitempty"`
	Address       string        `json:"address,omitempty"`        // LAN-routable "host:port" advertised by the hypervisor.
	PublicAddress string        `json:"public_address,omitempty"` // Operator-set WAN-routable "host:port"; empty when not configured.
	// DiscoveryURL is the hypervisor's dmsg-discovery proxy for visors to use first, empty if
	// unreachable and unconfigured. A visor saves it, effective at restart.
	DiscoveryURL string `json:"discovery_url,omitempty"`
}

// RoutingRuleResp is one routing rule as the summary and the hypervisor API
// report it: its route ID and a hex or summarized form of the rule.
type RoutingRuleResp struct {
	Key     routing.RouteID      `json:"key"`
	Rule    string               `json:"rule"`
	Summary *routing.RuleSummary `json:"rule_summary,omitempty"`
}
