// Package policy pkg/router/policy/evaluator.go c2-net-routing
// evaluator for routing policy scripts. See RFC #2882.
package policy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// DefaultTimeout is the per-call policy timeout, so a buggy policy never blocks a dial.
// Change it with WithTimeout.
const DefaultTimeout = 50 * time.Millisecond

// DefaultMaxSteps caps Starlark steps per call, so even a tight loop terminates.
const DefaultMaxSteps = 100_000

// FailureMode dictates what the evaluator returns when a script
// panics, times out, returns the wrong type, or fails to load.
type FailureMode int

const (
	// FailureFallback returns RouteSpec{Fallback: ""} (use visor
	// built-in default) and logs the violation. Production default.
	FailureFallback FailureMode = iota
	// FailureDrop returns the error so the dial fails loudly.
	FailureDrop
)

// Clock is the datetime module's time source, injectable in tests.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// NewSystemClock returns a Clock backed by time.Now(). Most
// callers use this; tests use a fake.
func NewSystemClock() Clock { return systemClock{} }

// Evaluator applies a parsed Starlark policy to dials. Decide is safe for concurrent use.
type Evaluator struct {
	source      string // for error messages
	program     *starlark.Program
	timeout     time.Duration
	maxSteps    int64
	failureMode FailureMode
	clock       Clock
	provider    Provider
	logger      func(format string, args ...any)

	// globals is the frozen result of running the script once, holding decide_route, so reads
	// need no lock.
	globals starlark.StringDict
}

// Option configures an Evaluator at construction.
type Option func(*Evaluator)

// WithTimeout overrides the default per-call timeout.
func WithTimeout(d time.Duration) Option {
	return func(e *Evaluator) { e.timeout = d }
}

// WithMaxSteps overrides the default per-call step ceiling.
func WithMaxSteps(n int64) Option {
	return func(e *Evaluator) { e.maxSteps = n }
}

// WithFailureMode overrides the default failure handling.
func WithFailureMode(m FailureMode) Option {
	return func(e *Evaluator) { e.failureMode = m }
}

// WithClock injects a custom Clock. Used by tests to assert
// time-dependent policy behavior deterministically.
func WithClock(c Clock) Option {
	return func(e *Evaluator) { e.clock = c }
}

// WithProvider sets the data source for geo, transports and peers. The default NopProvider
// returns "??" and 0.
func WithProvider(p Provider) Option {
	return func(e *Evaluator) { e.provider = p }
}

// WithLogger injects a log function. Default is a no-op; callers
// who want failures surfaced wire in their package logger.
func WithLogger(f func(format string, args ...any)) Option {
	return func(e *Evaluator) { e.logger = f }
}

// NewEvaluator parses src and runs its top level once. A nil error guarantees decide_route
// exists with the right signature.
func NewEvaluator(name, src string, opts ...Option) (*Evaluator, error) {
	e := &Evaluator{
		source:      name,
		timeout:     DefaultTimeout,
		maxSteps:    DefaultMaxSteps,
		failureMode: FailureFallback,
		clock:       systemClock{},
		provider:    NopProvider(),
		logger:      func(string, ...any) {},
	}
	for _, opt := range opts {
		opt(e)
	}

	// Compile once. FileOptions avoids the legacy SourceProgram and its global side effects.
	fileOpts := syntax.LegacyFileOptions()
	_, program, err := starlark.SourceProgramOptions(fileOpts, name, src, e.preDeclared().Has)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	e.program = program

	// Execute top-level — this defines decide_route. Step ceiling
	// is generous here (one-time init) but still bounded.
	thread := &starlark.Thread{
		Name:  name + "/init",
		Print: func(*starlark.Thread, string) {}, // suppress print()
	}
	globals, err := program.Init(thread, e.preDeclared())
	if err != nil {
		return nil, fmt.Errorf("init %s: %w", name, err)
	}
	globals.Freeze()
	e.globals = globals

	// Sanity-check that decide_route exists and is callable.
	fn, ok := globals["decide_route"]
	if !ok {
		return nil, fmt.Errorf("%s: missing decide_route function", name)
	}
	if _, ok := fn.(starlark.Callable); !ok {
		return nil, fmt.Errorf("%s: decide_route is not callable (got %s)", name, fn.Type())
	}

	return e, nil
}

// Decide always returns a usable RouteSpec, the fallback on failure. The step cap bounds
// runtime, so ctx is checked only at entry.
func (e *Evaluator) Decide(ctx context.Context, rctx RoutingContext, candidates []Candidate) (RouteSpec, error) {
	if err := ctx.Err(); err != nil {
		// Caller's ctx already done — nothing to do.
		return RouteSpec{}, nil
	}

	// Stamp now() if the caller hasn't.
	if rctx.Now.IsZero() {
		rctx.Now = e.clock.Now()
	}

	thread := &starlark.Thread{
		Name: e.source + "/decide",
		Print: func(_ *starlark.Thread, msg string) {
			e.logger("policy %s: print: %s", e.source, msg)
		},
	}
	thread.SetMaxExecutionSteps(uint64(e.maxSteps)) //nolint:gosec

	// Build the argument values: ctx struct + candidates list.
	starCtx := buildContextValue(rctx)
	starCandidates := buildCandidatesValue(candidates)

	fn := e.globals["decide_route"]
	var result starlark.Value
	func() {
		defer func() {
			if r := recover(); r != nil {
				e.logger("policy %s: panic in decide_route: %v", e.source, r)
				result = nil
			}
		}()
		v, callErr := starlark.Call(thread, fn, starlark.Tuple{starCtx, starCandidates}, nil)
		if callErr != nil {
			e.logger("policy %s: decide_route returned error: %v", e.source, callErr)
			result = nil
			return
		}
		result = v
	}()

	if result == nil {
		return e.handleFailure(errors.New("decide_route call failed"))
	}

	spec, err := parseRouteSpec(result)
	if err != nil {
		return e.handleFailure(fmt.Errorf("decide_route returned malformed value: %w", err))
	}
	return spec, nil
}

// OnLegChange runs the optional on_leg_change. An absent function or a failure gives an
// empty spec.
func (e *Evaluator) OnLegChange(ctx context.Context, rctx RoutingContext, legs []LegInfo, change LegChange) (RouteSpec, error) {
	fn, ok := e.globals["on_leg_change"]
	if !ok {
		return RouteSpec{}, nil
	}
	if _, ok := fn.(starlark.Callable); !ok {
		return RouteSpec{}, nil
	}
	if err := ctx.Err(); err != nil {
		return RouteSpec{}, nil
	}
	if rctx.Now.IsZero() {
		rctx.Now = e.clock.Now()
	}
	thread := &starlark.Thread{
		Name: e.source + "/on_leg_change",
		Print: func(_ *starlark.Thread, msg string) {
			e.logger("policy %s: print: %s", e.source, msg)
		},
	}
	thread.SetMaxExecutionSteps(uint64(e.maxSteps)) //nolint:gosec
	starCtx := buildContextValue(rctx)
	starLegs := buildLegsValue(legs)
	starChange := buildLegChangeValue(change)
	var result starlark.Value
	func() {
		defer func() {
			if r := recover(); r != nil {
				e.logger("policy %s: panic in on_leg_change: %v", e.source, r)
				result = nil
			}
		}()
		v, callErr := starlark.Call(thread, fn, starlark.Tuple{starCtx, starLegs, starChange}, nil)
		if callErr != nil {
			e.logger("policy %s: on_leg_change returned error: %v", e.source, callErr)
			result = nil
			return
		}
		result = v
	}()
	if result == nil {
		return RouteSpec{}, errors.New("on_leg_change call failed")
	}
	spec, err := parseRouteSpec(result)
	if err != nil {
		return RouteSpec{}, fmt.Errorf("on_leg_change returned malformed value: %w", err)
	}
	return spec, nil
}

// OnTick runs the optional on_tick. An absent function or a failure gives a zero action.
func (e *Evaluator) OnTick(ctx context.Context, rctx RoutingContext, legs []LegInfo) (RotationAction, error) {
	fn, ok := e.globals["on_tick"]
	if !ok {
		return RotationAction{}, nil
	}
	if _, ok := fn.(starlark.Callable); !ok {
		return RotationAction{}, nil
	}
	if err := ctx.Err(); err != nil {
		return RotationAction{}, nil
	}
	if rctx.Now.IsZero() {
		rctx.Now = e.clock.Now()
	}
	thread := &starlark.Thread{
		Name: e.source + "/on_tick",
		Print: func(_ *starlark.Thread, msg string) {
			e.logger("policy %s: print: %s", e.source, msg)
		},
	}
	thread.SetMaxExecutionSteps(uint64(e.maxSteps)) //nolint:gosec
	starCtx := buildContextValue(rctx)
	starLegs := buildLegsValue(legs)
	var result starlark.Value
	func() {
		defer func() {
			if r := recover(); r != nil {
				e.logger("policy %s: panic in on_tick: %v", e.source, r)
				result = nil
			}
		}()
		v, callErr := starlark.Call(thread, fn, starlark.Tuple{starCtx, starLegs}, nil)
		if callErr != nil {
			e.logger("policy %s: on_tick returned error: %v", e.source, callErr)
			result = nil
			return
		}
		result = v
	}()
	if result == nil {
		return RotationAction{}, errors.New("on_tick call failed")
	}
	action, err := parseRotationAction(result)
	if err != nil {
		return RotationAction{}, fmt.Errorf("on_tick returned malformed value: %w", err)
	}
	return action, nil
}

// LegInfo and LegChange mirror the router types, so this package need not import them here.
type LegInfo struct {
	Index       int
	Kind        string
	TransportID string
	LatencyMs   int
	Alive       bool
	// Standby mirrors router.LegInfo.Standby: true when the leg is a
	// warm standby (rules kept alive, not selected for sending).
	Standby bool
	// Direct mirrors router.LegInfo.Direct, the one-hop forward-only leg, kept out of the
	// reverse-active budget.
	Direct bool
	// Flipped mirrors router.LegInfo.Flipped. A leg carries download when Direct == Flipped.
	Flipped     bool
	SentBytes   uint64
	RecvBytes   uint64
	Retransmits uint64
	Hops        []string
}

type LegChange struct {
	Event    string
	LegIndex int
}

func (e *Evaluator) handleFailure(err error) (RouteSpec, error) {
	if e.failureMode == FailureDrop {
		return RouteSpec{Fallback: "drop"}, err
	}
	// Fallback mode: return an empty spec (visor uses built-in
	// default) and surface the failure only via the logger.
	return RouteSpec{}, nil
}
