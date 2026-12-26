//go:build !tinygo

// Package wasm pkg/router/policy/wasm/evaluator.go c2-net-routing
//
// WASM Evaluator. Guests export alloc, free and decide_route (returning ptr | len<<32),
// optionally on_leg_change. Calls are serialized by a mutex.
package wasm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"github.com/skycoin/skywire/pkg/router/policy"
	"github.com/skycoin/skywire/pkg/router/policy/preset"
)

// wasmPtr narrows a wazero result to a WASM32 pointer with a range check (gosec G115).
func wasmPtr(v uint64) (uint32, bool) {
	if v > math.MaxUint32 {
		return 0, false
	}
	return uint32(v), true
}

// Clock mirrors policy.Clock so the wasm evaluator can be
// driven by an injected clock in tests.
type Clock interface {
	Now() time.Time
}

// Evaluator wraps a compiled wazero module + an instantiated
// module instance.
type Evaluator struct {
	source   string
	runtime  wazero.Runtime
	compiled wazero.CompiledModule
	hostEnv  *hostEnv
	clock    Clock
	maxSteps int64
	logger   func(format string, args ...any)
	// preset, if set, is stamped into input wires for bundle dispatch.
	preset string

	mu           sync.Mutex
	instance     api.Module
	exportDecide api.Function
	exportLeg    api.Function
	exportTick   api.Function
	exportAlloc  api.Function
}

// Option configures an Evaluator at construction.
type Option func(*Evaluator)

// WithProvider injects the data Provider for the host stdlib.
func WithProvider(p policy.Provider) Option {
	return func(e *Evaluator) { e.hostEnv.provider = p }
}

// WithLogger overrides the default no-op logger.
func WithLogger(f func(format string, args ...any)) Option {
	return func(e *Evaluator) {
		e.logger = f
		e.hostEnv.logger = f
	}
}

// WithClock injects a Clock for ctx.NowUnixNano stamping.
func WithClock(c Clock) Option {
	return func(e *Evaluator) { e.clock = c }
}

// WithPreset sets the preset name for the bundle module. Leave unset for single-preset
// modules.
func WithPreset(name string) Option {
	return func(e *Evaluator) { e.preset = name }
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// NewSystemClock returns a Clock backed by time.Now.
func NewSystemClock() Clock { return systemClock{} }

// NewEvaluator compiles the WASM module into a ready Evaluator.
func NewEvaluator(name string, wasmBytes []byte, opts ...Option) (*Evaluator, error) {
	ctx := context.Background()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCloseOnContextDone(true))

	env := &hostEnv{
		source: name,
		logger: func(string, ...any) {},
	}
	e := &Evaluator{
		source:   name,
		runtime:  rt,
		hostEnv:  env,
		clock:    systemClock{},
		maxSteps: policy.DefaultMaxSteps,
		logger:   func(string, ...any) {},
	}
	for _, opt := range opts {
		opt(e)
	}

	// TinyGo's wasi target needs wasi_snapshot_preview1 to instantiate.
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx) //nolint:errcheck
		return nil, fmt.Errorf("wasm: instantiate wasi: %w", err)
	}

	builder := rt.NewHostModuleBuilder("skywire")
	installHostFunctions(ctx, env, builder)
	if _, err := builder.Instantiate(ctx); err != nil {
		_ = rt.Close(ctx) //nolint:errcheck
		return nil, fmt.Errorf("wasm: instantiate host module: %w", err)
	}

	compiled, err := rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		_ = rt.Close(ctx) //nolint:errcheck
		return nil, fmt.Errorf("wasm: compile %s: %w", name, err)
	}
	e.compiled = compiled

	// No automatic _start, since TinyGo's main would proc_exit and close the module before the
	// exports are called.
	instance, err := rt.InstantiateModule(ctx, compiled,
		wazero.NewModuleConfig().
			WithName(name).
			WithStartFunctions())
	if err != nil {
		_ = rt.Close(ctx) //nolint:errcheck
		return nil, fmt.Errorf("wasm: instantiate %s: %w", name, err)
	}
	// _initialize sets up globals and heap without running main().
	if initFn := instance.ExportedFunction("_initialize"); initFn != nil {
		if _, err := initFn.Call(ctx); err != nil {
			_ = rt.Close(ctx) //nolint:errcheck
			return nil, fmt.Errorf("wasm: %s _initialize: %w", name, err)
		}
	}
	e.instance = instance
	e.exportDecide = instance.ExportedFunction("decide_route")
	if e.exportDecide == nil {
		_ = rt.Close(ctx) //nolint:errcheck
		return nil, fmt.Errorf("wasm: %s missing exported decide_route", name)
	}
	e.exportLeg = instance.ExportedFunction("on_leg_change") // optional
	e.exportTick = instance.ExportedFunction("on_tick")      // optional
	e.exportAlloc = instance.ExportedFunction("alloc")
	if e.exportAlloc == nil {
		_ = rt.Close(ctx) //nolint:errcheck
		return nil, fmt.Errorf("wasm: %s missing exported alloc", name)
	}

	return e, nil
}

// Close releases the runtime and module. It is safe alongside Decide, and later calls fail.
func (e *Evaluator) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runtime != nil {
		_ = e.runtime.Close(context.Background()) //nolint:errcheck
		e.runtime = nil
	}
	return nil
}

// Decide marshals (rctx, candidates) to JSON, calls the guest's
// decide_route, and unmarshals the returned RouteSpec.
func (e *Evaluator) Decide(ctx context.Context, rctx policy.RoutingContext, candidates []policy.Candidate) (policy.RouteSpec, error) {
	if err := ctx.Err(); err != nil {
		return policy.RouteSpec{}, nil
	}
	if rctx.Now.IsZero() {
		rctx.Now = e.clock.Now()
	}
	// Apply overrides to the host atomics before stamping the wire, so they persist into later
	// on_tick calls.
	preset.ApplyOverrideTunables(rctx.CLIOverrides)
	input := DecideInputWire{
		Ctx:        wireFromCtx(rctx),
		Candidates: wireFromCandidates(candidates),
		Preset:     e.preset,
	}
	stampTunables(&input.AdaptCap, &input.AdaptRevActive, &input.AdaptStandbyMax)
	out, err := e.call(ctx, e.exportDecide, "decide_route", input)
	if err != nil {
		return policy.RouteSpec{}, err
	}
	return specFromWire(out), nil
}

// OnTick calls the optional on_tick export. Absence or error gives a zero action, so a bad
// guest cannot drop legs.
func (e *Evaluator) OnTick(ctx context.Context, rctx policy.RoutingContext, legs []policy.LegInfo) (policy.RotationAction, error) {
	if e.exportTick == nil {
		return policy.RotationAction{}, nil
	}
	if err := ctx.Err(); err != nil {
		return policy.RotationAction{}, nil
	}
	if rctx.Now.IsZero() {
		rctx.Now = e.clock.Now()
	}
	input := TickInputWire{
		Ctx:    wireFromCtx(rctx),
		Legs:   wireFromLegs(legs),
		Preset: e.preset,
	}
	stampTunables(&input.AdaptCap, &input.AdaptRevActive, &input.AdaptStandbyMax)
	wire, err := e.callRotation(ctx, e.exportTick, "on_tick", input)
	if err != nil {
		return policy.RotationAction{}, err
	}
	return rotationFromWire(wire), nil
}

// callRotation is call for on_tick, decoding RotationActionWire.
func (e *Evaluator) callRotation(ctx context.Context, fn api.Function, name string, input any) (RotationActionWire, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runtime == nil {
		return RotationActionWire{}, errors.New("wasm: evaluator closed")
	}
	jsonIn, err := json.Marshal(input)
	if err != nil {
		return RotationActionWire{}, fmt.Errorf("wasm: marshal %s input: %w", name, err)
	}
	allocRes, err := e.exportAlloc.Call(ctx, uint64(len(jsonIn)))
	if err != nil || len(allocRes) == 0 {
		return RotationActionWire{}, fmt.Errorf("wasm: alloc for %s failed: %v", name, err)
	}
	inPtr, ok := wasmPtr(allocRes[0])
	if !ok {
		return RotationActionWire{}, fmt.Errorf("wasm: alloc for %s returned out-of-range ptr %d", name, allocRes[0])
	}
	if ok := e.instance.Memory().Write(inPtr, jsonIn); !ok {
		return RotationActionWire{}, fmt.Errorf("wasm: write %s input to memory failed", name)
	}
	res, err := fn.Call(ctx, uint64(inPtr), uint64(len(jsonIn)))
	if err != nil {
		return RotationActionWire{}, fmt.Errorf("wasm: %s call failed: %w", name, err)
	}
	if len(res) == 0 {
		return RotationActionWire{}, nil
	}
	outPtr, outLen := unpackPtrLen(res[0])
	if outLen == 0 {
		return RotationActionWire{}, nil
	}
	jsonOut, ok := e.instance.Memory().Read(outPtr, outLen)
	if !ok {
		return RotationActionWire{}, fmt.Errorf("wasm: read %s output failed", name)
	}
	var action RotationActionWire
	if err := json.Unmarshal(jsonOut, &action); err != nil {
		return RotationActionWire{}, fmt.Errorf("wasm: unmarshal %s output: %w", name, err)
	}
	return action, nil
}

func rotationFromWire(w RotationActionWire) policy.RotationAction {
	return policy.RotationAction{
		DropLegs:           append([]int(nil), w.DropLegs...),
		AddLeg:             w.AddLeg,
		ExcludeHops:        append([]string(nil), w.ExcludeHops...),
		DemoteToStandby:    append([]int(nil), w.DemoteToStandby...),
		PromoteFromStandby: append([]int(nil), w.PromoteFromStandby...),
		AddForwardLeg:      w.AddForwardLeg,
	}
}

// OnLegChange invokes the optional on_leg_change export. Returns
// an empty spec when the module doesn't export it.
func (e *Evaluator) OnLegChange(ctx context.Context, rctx policy.RoutingContext, legs []policy.LegInfo, change policy.LegChange) (policy.RouteSpec, error) {
	if e.exportLeg == nil {
		return policy.RouteSpec{}, nil
	}
	if err := ctx.Err(); err != nil {
		return policy.RouteSpec{}, nil
	}
	if rctx.Now.IsZero() {
		rctx.Now = e.clock.Now()
	}
	input := LegChangeInputWire{
		Ctx:    wireFromCtx(rctx),
		Legs:   wireFromLegs(legs),
		Change: LegChangeWire{Event: change.Event, LegIndex: change.LegIndex},
		Preset: e.preset,
	}
	stampTunables(&input.AdaptCap, &input.AdaptRevActive, &input.AdaptStandbyMax)
	return e.callExport(ctx, e.exportLeg, "on_leg_change", input)
}

// call marshals input to JSON into a guest buffer, calls fn and decodes the returned
// RouteSpec.
func (e *Evaluator) call(ctx context.Context, fn api.Function, name string, input any) (RouteSpecWire, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runtime == nil {
		return RouteSpecWire{}, errors.New("wasm: evaluator closed")
	}
	jsonIn, err := json.Marshal(input)
	if err != nil {
		return RouteSpecWire{}, fmt.Errorf("wasm: marshal %s input: %w", name, err)
	}
	allocRes, err := e.exportAlloc.Call(ctx, uint64(len(jsonIn)))
	if err != nil || len(allocRes) == 0 {
		return RouteSpecWire{}, fmt.Errorf("wasm: alloc for %s failed: %v", name, err)
	}
	inPtr, ok := wasmPtr(allocRes[0])
	if !ok {
		return RouteSpecWire{}, fmt.Errorf("wasm: alloc for %s returned out-of-range ptr %d", name, allocRes[0])
	}
	if ok := e.instance.Memory().Write(inPtr, jsonIn); !ok {
		return RouteSpecWire{}, fmt.Errorf("wasm: write %s input to memory failed", name)
	}
	res, err := fn.Call(ctx, uint64(inPtr), uint64(len(jsonIn)))
	if err != nil {
		return RouteSpecWire{}, fmt.Errorf("wasm: %s call failed: %w", name, err)
	}
	if len(res) == 0 {
		return RouteSpecWire{}, nil
	}
	outPtr, outLen := unpackPtrLen(res[0])
	if outLen == 0 {
		return RouteSpecWire{}, nil
	}
	jsonOut, ok := e.instance.Memory().Read(outPtr, outLen)
	if !ok {
		return RouteSpecWire{}, fmt.Errorf("wasm: read %s output failed", name)
	}
	var spec RouteSpecWire
	if err := json.Unmarshal(jsonOut, &spec); err != nil {
		return RouteSpecWire{}, fmt.Errorf("wasm: unmarshal %s output: %w", name, err)
	}
	return spec, nil
}

// callExport is the OnLegChange variant — same shape but
// returns the projected policy.RouteSpec directly.
func (e *Evaluator) callExport(ctx context.Context, fn api.Function, name string, input any) (policy.RouteSpec, error) {
	wire, err := e.call(ctx, fn, name, input)
	if err != nil {
		return policy.RouteSpec{}, err
	}
	return specFromWire(wire), nil
}

// stampTunables copies the host's adaptive widths into the input wire, since the guest
// cannot see host setters. They are always >= 1.
func stampTunables(cap, revActive, standbyMax *int) {
	*cap = preset.AdaptCap()
	*revActive = preset.AdaptRevActive()
	*standbyMax = preset.AdaptStandbyMax()
}

// SelfHealTarget is the adaptive preset's live pool size, active plus standby, so lowering
// it re-caps self-heal. ok=false for other presets.
func (e *Evaluator) SelfHealTarget() (int, bool) {
	if e.preset == "adaptive" {
		return preset.AdaptRevActive() + preset.AdaptStandbyMax(), true
	}
	return 0, false
}

// wireFromCtx flattens a policy.RoutingContext to its wire shape.
func wireFromCtx(r policy.RoutingContext) RoutingContextWire {
	return RoutingContextWire{
		App:               r.App,
		PeerPK:            r.PeerPK,
		Port:              r.Port,
		LocalPort:         r.LocalPort,
		NowUnixNano:       r.Now.UnixNano(),
		CLIOverrides:      r.CLIOverrides,
		DirectDial:        r.DirectDial,
		TransportKind:     r.TransportKind,
		ReverseCandidates: wireFromCandidates(r.ReverseCandidates),
	}
}

func wireFromCandidates(cs []policy.Candidate) []CandidateWire {
	out := make([]CandidateWire, len(cs))
	for i, c := range cs {
		out[i] = CandidateWire{
			Hops:           c.Hops,
			HopsGeo:        c.HopsGeo,
			EstLatencyMs:   c.EstLatencyMs,
			TransportKinds: c.TransportKinds,
		}
	}
	return out
}

func wireFromLegs(legs []policy.LegInfo) []LegInfoWire {
	out := make([]LegInfoWire, len(legs))
	for i, l := range legs {
		out[i] = LegInfoWire{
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

func specFromWire(w RouteSpecWire) policy.RouteSpec {
	out := policy.RouteSpec{
		Mux:                     w.Mux,
		ForwardMux:              w.ForwardMux,
		ReverseMux:              w.ReverseMux,
		MinHops:                 w.MinHops,
		ForwardMinHops:          w.ForwardMinHops,
		ReverseMinHops:          w.ReverseMinHops,
		Fallback:                w.Fallback,
		Distribution:            w.Distribution,
		RotationIntervalSeconds: w.RotationIntervalSeconds,
	}
	if w.Chosen != nil {
		c := candidateFromWire(*w.Chosen)
		out.Chosen = &c
	}
	if w.ReverseChosen != nil {
		c := candidateFromWire(*w.ReverseChosen)
		out.ReverseChosen = &c
	}
	return out
}

func candidateFromWire(w CandidateWire) policy.Candidate {
	return policy.Candidate{
		Hops:           w.Hops,
		HopsGeo:        w.HopsGeo,
		EstLatencyMs:   w.EstLatencyMs,
		TransportKinds: w.TransportKinds,
	}
}
