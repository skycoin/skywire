// Package policy pkg/router/policy/hook.go c2-net-routing
//
// Adapts a Loader into router.DialHook, keeping pkg/router free of Starlark.
package policy

import (
	"context"
	"sync"

	"github.com/skycoin/skywire/pkg/router"
)

// Hook is a router.DialHook over a default and per-app loaders. A registered per-app loader
// wins even when inactive.
type Hook struct {
	loader   Engine
	provider Provider // used for HopsGeo enrichment during SelectRoute
	logger   func(format string, args ...any)

	mu    sync.RWMutex
	byApp map[string]Engine
}

// HookOption configures a Hook at construction.
type HookOption func(*Hook)

// WithHookProvider supplies candidate metadata. Without it HopsGeo is "??" and
// TransportKinds empty, so such filters match nothing.
func WithHookProvider(p Provider) HookOption {
	return func(h *Hook) { h.provider = p }
}

// WithHookLogger sets the log function for non-fatal events. The default is a no-op.
func WithHookLogger(f func(format string, args ...any)) HookOption {
	return func(h *Hook) { h.logger = f }
}

// NewHook wraps a Starlark or WASM Engine as a DialHook. A nil engine is a no-op until
// RegisterApp adds one.
func NewHook(l Engine, opts ...HookOption) *Hook {
	h := &Hook{loader: l, logger: func(string, ...any) {}}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// HookSnapshot is a JSON-safe copy of the Hook's engine state.
type HookSnapshot struct {
	Default *EngineSnapshot
	PerApp  map[string]*EngineSnapshot
}

// EngineSnapshot is one engine's source (path, "<inline>" or "<noop>") and whether it is
// active.
type EngineSnapshot struct {
	Source string
	Active bool
}

// Snapshot returns the current engine state, safe to call concurrently.
func (h *Hook) Snapshot() HookSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := HookSnapshot{}
	if h.loader != nil {
		out.Default = &EngineSnapshot{
			Source: h.loader.Source(),
			Active: h.loader.Active(),
		}
	}
	if len(h.byApp) > 0 {
		out.PerApp = make(map[string]*EngineSnapshot, len(h.byApp))
		for name, eng := range h.byApp {
			if eng == nil {
				continue
			}
			out.PerApp[name] = &EngineSnapshot{
				Source: eng.Source(),
				Active: eng.Active(),
			}
		}
	}
	return out
}

// SetDefault swaps the default engine and returns the old one for cleanup.
func (h *Hook) SetDefault(l Engine) Engine {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev := h.loader
	h.loader = l
	return prev
}

// RegisterApp sets a per-app engine and returns the old one. Close it after a swap, to
// release the wazero runtime and watcher.
func (h *Hook) RegisterApp(appName string, l Engine) Engine {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byApp == nil {
		h.byApp = make(map[string]Engine)
	}
	prev := h.byApp[appName]
	if l == nil {
		delete(h.byApp, appName)
	} else {
		h.byApp[appName] = l
	}
	return prev
}

// loaderFor returns the app's engine or the default, under an RLock.
func (h *Hook) loaderFor(appName string) Engine {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.byApp != nil {
		if l, ok := h.byApp[appName]; ok {
			return l
		}
	}
	return h.loader
}

// BeforeDial implements router.DialHook. A broken script gives an empty adjustment or, with
// FailureDrop, an error the router logs and ignores.
func (h *Hook) BeforeDial(ctx context.Context, info router.DialInfo) (router.DialAdjustment, error) {
	loader := h.loaderFor(info.AppName)
	if loader == nil || !loader.Active() {
		return router.DialAdjustment{}, nil
	}
	rctx := RoutingContext{
		App:           info.AppName,
		PeerPK:        info.PeerPK.Hex(),
		Port:          uint16(info.RPort),
		CLIOverrides:  info.CLIOverrides,
		DirectDial:    info.DirectDial,
		TransportKind: info.TransportKind,
	}
	spec, err := loader.Decide(ctx, rctx, nil)
	if err != nil {
		return router.DialAdjustment{}, err
	}
	// AvoidDirect needs an overlay, either for MinHops >= 2 or for a mux above 1, since a direct
	// transport is one conn even at min_hops=1.
	avoidDirect := spec.MinHops >= 2 ||
		spec.ForwardMinHops >= 2 ||
		spec.ReverseMinHops >= 2 ||
		spec.Mux > 1 ||
		spec.ForwardMux > 1 ||
		spec.ReverseMux > 1
	adj := router.DialAdjustment{
		MuxRoutes:               spec.Mux,
		ForwardMuxRoutes:        spec.ForwardMux,
		ReverseMuxRoutes:        spec.ReverseMux,
		MinHops:                 spec.MinHops,
		ForwardMinHops:          spec.ForwardMinHops,
		ReverseMinHops:          spec.ReverseMinHops,
		Fallback:                spec.Fallback,
		RotationIntervalSeconds: spec.RotationIntervalSeconds,
		AvoidDirect:             avoidDirect,
	}
	// A bad distribution descriptor keeps the rest of the adjustment.
	if dist, perr := ParseDistribution(spec.Distribution); perr != nil {
		h.logger("policy %s: invalid distribution %q: %v", info.AppName, spec.Distribution, perr)
	} else {
		adj.Distribution = dist
	}
	return adj, nil
}

// SelectRoute implements router.RouteSelectingHook. The script's Chosen is matched back by
// Hops, which it cannot fabricate. Empty means -1.
func (h *Hook) SelectRoute(ctx context.Context, info router.DialInfo, forward, reverse []router.CandidateInfo) (router.RouteSelection, error) {
	loader := h.loaderFor(info.AppName)
	if loader == nil || !loader.Active() || len(forward) == 0 {
		return router.RouteSelection{Chosen: -1, ReverseChosen: -1}, nil
	}
	prov := h.provider
	if prov == nil {
		prov = NopProvider()
	}
	enrich := func(cs []router.CandidateInfo) []Candidate {
		out := make([]Candidate, 0, len(cs))
		for _, c := range cs {
			geoCodes := make([]string, len(c.Hops))
			kinds := make([]string, 0, len(c.Hops))
			seenKinds := make(map[string]struct{}, len(c.Hops))
			for i, pk := range c.Hops {
				geoCodes[i] = prov.Geo(pk)
				if k := prov.Kind(pk); k != "" {
					if _, ok := seenKinds[k]; !ok {
						kinds = append(kinds, k)
						seenKinds[k] = struct{}{}
					}
				}
			}
			out = append(out, Candidate{
				Hops:           append([]string(nil), c.Hops...),
				HopsGeo:        geoCodes,
				EstLatencyMs:   c.EstLatencyMs,
				TransportKinds: kinds,
			})
		}
		return out
	}
	policyCandidates := enrich(forward)
	policyReverse := enrich(reverse)
	rctx := RoutingContext{
		App:               info.AppName,
		PeerPK:            info.PeerPK.Hex(),
		Port:              uint16(info.RPort),
		CLIOverrides:      info.CLIOverrides,
		ReverseCandidates: policyReverse,
	}
	spec, err := loader.Decide(ctx, rctx, policyCandidates)
	if err != nil {
		return router.RouteSelection{Chosen: -1, ReverseChosen: -1}, err
	}
	if spec.Fallback == "drop" {
		return router.RouteSelection{Drop: true, Chosen: -1, ReverseChosen: -1}, nil
	}
	// An empty or bad descriptor leaves BeforeDial's distribution in effect.
	var dist router.DistributionConfig
	if d, perr := ParseDistribution(spec.Distribution); perr != nil {
		h.logger("policy %s: invalid distribution in SelectRoute %q: %v",
			info.AppName, spec.Distribution, perr)
	} else {
		dist = d
	}
	fwdIdx := -1
	if spec.Chosen != nil {
		fwdIdx = matchCandidate(policyCandidates, *spec.Chosen)
	}
	revIdx := -1
	if spec.ReverseChosen != nil {
		revIdx = matchCandidate(policyReverse, *spec.ReverseChosen)
	}
	return router.RouteSelection{
		Chosen:        fwdIdx,
		ReverseChosen: revIdx,
		Distribution:  dist,
	}, nil
}

// matchCandidate finds want in pool by Hops, or -1 for a fabricated candidate.
func matchCandidate(pool []Candidate, want Candidate) int {
	for i, c := range pool {
		if hopsEqual(c.Hops, want.Hops) {
			return i
		}
	}
	return -1
}

func hopsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// OnTick runs the engine's on_tick. Errors give a zero action, so a bad script cannot drop
// legs.
func (h *Hook) OnTick(info router.DialInfo, legs []router.LegInfo) router.RotationAction {
	loader := h.loaderFor(info.AppName)
	if loader == nil || !loader.Active() {
		return router.RotationAction{}
	}
	policyLegs := make([]LegInfo, 0, len(legs))
	for _, l := range legs {
		policyLegs = append(policyLegs, LegInfo{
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
		})
	}
	rctx := RoutingContext{
		App:       info.AppName,
		PeerPK:    info.PeerPK.Hex(),
		Port:      uint16(info.RPort),
		LocalPort: uint16(info.LPort),
	}
	action, err := loader.OnTick(context.Background(), rctx, policyLegs)
	if err != nil {
		h.logger("policy %s: OnTick error: %v", info.AppName, err)
		return router.RotationAction{}
	}
	return router.RotationAction{
		DropLegs:           append([]int(nil), action.DropLegs...),
		AddLeg:             action.AddLeg,
		ExcludeHops:        append([]string(nil), action.ExcludeHops...),
		DemoteToStandby:    append([]int(nil), action.DemoteToStandby...),
		PromoteFromStandby: append([]int(nil), action.PromoteFromStandby...),
		AddForwardLeg:      action.AddForwardLeg,
	}
}

// SelfHealTarget implements router.SelfHealTargeter from the default engine. Without it
// preset visors keep the dial-time self-heal degree.
func (h *Hook) SelfHealTarget() (int, bool) {
	loader := h.loaderFor("")
	if loader == nil {
		return 0, false
	}
	if st, ok := loader.(interface{ SelfHealTarget() (int, bool) }); ok {
		return st.SelfHealTarget()
	}
	return 0, false
}

// OnLegChange implements router.LegChangeHook. DistributionUnset leaves the distribution
// unchanged.
func (h *Hook) OnLegChange(info router.DialInfo, legs []router.LegInfo, change router.LegChange) router.DistributionConfig {
	loader := h.loaderFor(info.AppName)
	if loader == nil || !loader.Active() {
		return router.DistributionConfig{}
	}
	policyLegs := make([]LegInfo, 0, len(legs))
	for _, l := range legs {
		policyLegs = append(policyLegs, LegInfo{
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
		})
	}
	policyChange := LegChange{Event: change.Event, LegIndex: change.LegIndex}
	rctx := RoutingContext{
		App:    info.AppName,
		PeerPK: info.PeerPK.Hex(),
		Port:   uint16(info.RPort),
	}
	spec, err := loader.OnLegChange(context.Background(), rctx, policyLegs, policyChange)
	if err != nil {
		h.logger("policy %s: OnLegChange error: %v", info.AppName, err)
		return router.DistributionConfig{}
	}
	dist, perr := ParseDistribution(spec.Distribution)
	if perr != nil {
		h.logger("policy %s: OnLegChange returned invalid distribution %q: %v",
			info.AppName, spec.Distribution, perr)
		return router.DistributionConfig{}
	}
	return dist
}
