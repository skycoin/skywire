//go:build tinygo

// Package wasm pkg/router/policy/wasm/evaluator_tinygo.go c2-net-routing
//
// The TinyGo build has no WASM engine, since wazero's compiler needs Go
// assembly that TinyGo cannot link. The embedded presets are plain Go in
// pkg/router/policy/preset, so this build calls them directly instead of
// through the bundle. A module loaded from a file still cannot run.
package wasm

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/router/policy"
	"github.com/skycoin/skywire/pkg/router/policy/preset"
)

var errNoWASM = errors.New("wasm routing policies are not available in the TinyGo build")

// Clock supplies the time to a policy.
type Clock interface{ Now() time.Time }

// Evaluator runs one embedded preset natively. It is the same dispatch the
// bundle guest does (docs/examples/routing-policies/wasm/bundle/abi_tinygo.go).
type Evaluator struct {
	preset string
	clock  Clock

	mu      sync.Mutex
	engines preset.Engines
}

// Option configures an Evaluator.
type Option func(*Evaluator)

// WithProvider is accepted and ignored. The presets read no provider data.
func WithProvider(policy.Provider) Option { return func(*Evaluator) {} }

// WithLogger is accepted and ignored.
func WithLogger(func(format string, args ...interface{})) Option { return func(*Evaluator) {} }

// WithClock injects a Clock for ctx.Now stamping.
func WithClock(c Clock) Option { return func(e *Evaluator) { e.clock = c } }

// WithPreset names the embedded preset the Evaluator runs.
func WithPreset(name string) Option { return func(e *Evaluator) { e.preset = name } }

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// NewSystemClock returns the wall clock.
func NewSystemClock() Clock { return systemClock{} }

// NewEvaluator returns a native evaluator for the preset WithPreset names.
// Without a preset name the caller wanted a compiled module, which this build
// cannot run.
func NewEvaluator(_ string, _ []byte, opts ...Option) (*Evaluator, error) {
	e := &Evaluator{clock: systemClock{}}
	for _, opt := range opts {
		opt(e)
	}
	if e.preset == "" {
		return nil, errNoWASM
	}
	return e, nil
}

// Close does nothing.
func (*Evaluator) Close() error { return nil }

// Decide runs the preset's decide logic.
func (e *Evaluator) Decide(ctx context.Context, rctx policy.RoutingContext, candidates []policy.Candidate) (policy.RouteSpec, error) {
	if err := ctx.Err(); err != nil {
		return policy.RouteSpec{}, nil
	}
	if rctx.Now.IsZero() {
		rctx.Now = e.clock.Now()
	}
	preset.ApplyOverrideTunables(rctx.CLIOverrides)
	spec := preset.Decide(e.preset, presetContext(rctx), presetCandidates(candidates))
	return specFromPreset(spec), nil
}

// OnTick runs the preset's tick controller for the route group rctx names.
func (e *Evaluator) OnTick(ctx context.Context, rctx policy.RoutingContext, legs []policy.LegInfo) (policy.RotationAction, error) {
	if err := ctx.Err(); err != nil {
		return policy.RotationAction{}, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	eng := e.engines.For(preset.GroupKey(rctx.PeerPK, rctx.Port, rctx.LocalPort))
	a := eng.OnTick(e.preset, presetLegs(legs))
	return policy.RotationAction{
		DropLegs:           a.DropLegs,
		AddLeg:             a.AddLeg,
		ExcludeHops:        a.ExcludeHops,
		DemoteToStandby:    a.DemoteToStandby,
		PromoteFromStandby: a.PromoteFromStandby,
		AddForwardLeg:      a.AddForwardLeg,
	}, nil
}

// OnLegChange returns the empty spec. The bundle exports no on_leg_change.
func (*Evaluator) OnLegChange(context.Context, policy.RoutingContext, []policy.LegInfo, policy.LegChange) (policy.RouteSpec, error) {
	return policy.RouteSpec{}, nil
}

// SelfHealTarget reports the adaptive preset's live pool size, as the wazero
// evaluator does.
func (e *Evaluator) SelfHealTarget() (int, bool) {
	if e.preset == "adaptive" {
		return preset.AdaptRevActive() + preset.AdaptStandbyMax(), true
	}
	return 0, false
}

func presetContext(r policy.RoutingContext) preset.Context {
	return preset.Context{
		App:               r.App,
		PeerPK:            r.PeerPK,
		Port:              r.Port,
		NowUnixNano:       r.Now.UnixNano(),
		CLIOverrides:      r.CLIOverrides,
		DirectDial:        r.DirectDial,
		TransportKind:     r.TransportKind,
		ReverseCandidates: presetCandidates(r.ReverseCandidates),
	}
}

func presetCandidates(cs []policy.Candidate) []preset.Candidate {
	if cs == nil {
		return nil
	}
	out := make([]preset.Candidate, len(cs))
	for i, c := range cs {
		out[i] = preset.Candidate{
			Hops:           c.Hops,
			HopsGeo:        c.HopsGeo,
			EstLatencyMs:   c.EstLatencyMs,
			TransportKinds: c.TransportKinds,
		}
	}
	return out
}

func presetLegs(ls []policy.LegInfo) []preset.LegInfo {
	out := make([]preset.LegInfo, len(ls))
	for i, l := range ls {
		out[i] = preset.LegInfo{
			Index:       l.Index,
			Kind:        l.Kind,
			TransportID: l.TransportID,
			LatencyMs:   l.LatencyMs,
			Alive:       l.Alive,
			Standby:     l.Standby,
			Direct:      l.Direct,
			Flipped:     l.Flipped,
			SentBytes:   l.SentBytes,
			RecvBytes:   l.RecvBytes,
			Retransmits: l.Retransmits,
			Hops:        l.Hops,
		}
	}
	return out
}

func presetCandidatePtr(c *preset.Candidate) *policy.Candidate {
	if c == nil {
		return nil
	}
	return &policy.Candidate{
		Hops:           c.Hops,
		HopsGeo:        c.HopsGeo,
		EstLatencyMs:   c.EstLatencyMs,
		TransportKinds: c.TransportKinds,
	}
}

func specFromPreset(s preset.Spec) policy.RouteSpec {
	return policy.RouteSpec{
		Chosen:                  presetCandidatePtr(s.Chosen),
		ReverseChosen:           presetCandidatePtr(s.ReverseChosen),
		Mux:                     s.Mux,
		ForwardMux:              s.ForwardMux,
		ReverseMux:              s.ReverseMux,
		MinHops:                 s.MinHops,
		ForwardMinHops:          s.ForwardMinHops,
		ReverseMinHops:          s.ReverseMinHops,
		Fallback:                s.Fallback,
		Distribution:            s.Distribution,
		RotationIntervalSeconds: s.RotationIntervalSeconds,
	}
}
