// Package rpcgrpc pkg/visor/rpcgrpc/server_policy_bandwidth.go c3-vis-core
// The policy-bw layer drives mux-bw through the routing-policy engine, like route_group.go.
// Only controlLoop touches active/all, and pumps share only atomics.
package rpcgrpc

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/router/policy"
	policywasm "github.com/skycoin/skywire/pkg/router/policy/wasm"
	wasmpresets "github.com/skycoin/skywire/pkg/router/policy/wasm/presets"
)

// muxBwDefaultTickInterval is the on_tick cadence when decide_route sets none.
const muxBwDefaultTickInterval = 10 * time.Second

// muxBwStandbyKeepalive is how often a standby leg pings to stay open and refresh latency.
const muxBwStandbyKeepalive = 3 * time.Second

// loadMuxBwPolicyEngine loads a policy value as pkg/visor/policy_loader.go does (preset,
// .wasm or Starlark).
func loadMuxBwPolicyEngine(raw string, logger func(string, ...any)) (policy.Engine, error) {
	prov := policy.NopProvider()
	if name, ok := strings.CutPrefix(raw, "preset:"); ok {
		if wasmpresets.Has(name) {
			return policywasm.NewLoaderBytes(name, wasmpresets.Bundle(),
				policywasm.WithPreset(name),
				policywasm.WithLogger(logger),
				policywasm.WithProvider(prov))
		}
		// Not a bundle preset — let the Starlark loader resolve preset:<name>
		// from its registry (or error on an unknown name).
	}
	if strings.HasPrefix(raw, "@") &&
		strings.EqualFold(filepath.Ext(strings.TrimPrefix(raw, "@")), ".wasm") {
		return policywasm.NewLoader(raw,
			policywasm.WithLogger(logger),
			policywasm.WithProvider(prov))
	}
	return policy.NewLoader(raw,
		policy.WithLogger(logger),
		policy.WithProvider(prov))
}

// muxBwController owns the policy-driven leg set for one policy-bw run.
type muxBwController struct {
	s      *PingServer
	cfg    *muxBwCfg
	engine policy.Engine
	emit   func(isMuxBandwidthEvent_Payload)

	// tickInterval is the on_tick cadence, set by decideAtDial from the
	// preset's rotation_interval_seconds (or the default).
	tickInterval time.Duration

	// active is what on_tick sees. all is append-only so Done counts dropped legs. Only
	// controlLoop touches them.
	active []*muxBwRouteState
	all    []*muxBwRouteState

	tracker   *muxBwSampleTracker
	nextIndex int // monotonic RouteIndex for added legs (conn-map key)

	pumpWg *sync.WaitGroup // shared with StreamMuxBandwidth's pump WaitGroup
}

// newMuxBwController loads the policy engine and returns a controller. The
// engine's Decide/OnTick are invoked later (decideAtDial / controlLoop).
func (s *PingServer) newMuxBwController(cfg *muxBwCfg, emit func(isMuxBandwidthEvent_Payload)) (*muxBwController, error) {
	eng, err := loadMuxBwPolicyEngine(cfg.RoutingPolicy, s.log.Debugf)
	if err != nil {
		return nil, fmt.Errorf("routing policy %q: %w", cfg.RoutingPolicy, err)
	}
	return &muxBwController{
		s:            s,
		cfg:          cfg,
		engine:       eng,
		emit:         emit,
		tickInterval: muxBwDefaultTickInterval,
		// Added legs start above the pump and probe indices to avoid conn key clashes.
		nextIndex: cfg.Routes + 1,
	}, nil
}

func (c *muxBwController) close() {
	if c.engine != nil {
		_ = c.engine.Close() //nolint:errcheck
	}
}

// routingContext builds the engine's RoutingContext from the app, leg count, min-hops and
// --override flags.
func (c *muxBwController) routingContext() policy.RoutingContext {
	overrides := map[string]string{}
	if c.cfg.Routes > 0 {
		overrides["mux_routes"] = strconv.Itoa(c.cfg.Routes)
	}
	if c.cfg.MinHops > 0 {
		overrides["min_hops"] = strconv.Itoa(c.cfg.MinHops)
	}
	// Explicit --override pairs go last so they beat the derived values.
	maps.Copy(overrides, c.cfg.CliOverrides)
	return policy.RoutingContext{
		App:          c.cfg.PolicyApp,
		PeerPK:       c.cfg.TargetPK.Hex(),
		CLIOverrides: overrides,
	}
}

// decideAtDial folds decide_route into cfg (largest mux count, min-hops, rotation cadence).
// An empty spec keeps the operator's flags.
func (c *muxBwController) decideAtDial(ctx context.Context) {
	spec, err := c.engine.Decide(ctx, c.routingContext(), nil)
	if err != nil {
		c.s.log.Debugf("policy-bw: decide_route failed (%v); keeping operator flags", err)
		return
	}
	mux := max(spec.ReverseMux, max(spec.ForwardMux, spec.Mux))
	if mux > 0 {
		c.cfg.Routes = mux
	}
	if spec.MinHops > 0 {
		c.cfg.MinHops = spec.MinHops
	}
	if spec.RotationIntervalSeconds > 0 {
		c.tickInterval = time.Duration(spec.RotationIntervalSeconds) * time.Second
	}
	c.s.log.Debugf("policy-bw: decide_route → routes=%d min_hops=%d tick=%s",
		c.cfg.Routes, c.cfg.MinHops, c.tickInterval)
}

// startPumps seeds the legs and starts a pump each. Call it once, before controlLoop starts,
// for happens-before on active/all.
func (c *muxBwController) startPumps(pumpCtx context.Context, routes []*muxBwRouteState, pumpStart time.Time, wg *sync.WaitGroup) {
	c.pumpWg = wg
	c.tracker = newMuxBwSampleTracker(pumpStart)
	for _, r := range routes {
		if !r.established.Load() {
			continue
		}
		c.all = append(c.all, r)
		c.active = append(c.active, r)
		r.activeFlag.Store(true)
		c.spawnPump(pumpCtx, r, pumpStart)
	}
}

// spawnPump starts one leg's pump goroutine with its own cancel so a drop can
// stop just this leg. Registers on the shared pump WaitGroup.
func (c *muxBwController) spawnPump(pumpCtx context.Context, rs *muxBwRouteState, pumpStart time.Time) {
	legCtx, cancel := context.WithCancel(pumpCtx)
	rs.pumpCancel = cancel
	c.pumpWg.Go(func() {
		defer rs.activeFlag.Store(false)
		c.pumpLeg(legCtx, rs, pumpStart)
	})
}

// pumpLeg bulk-pumps an active leg and only keepalive-pings a standby one, switching on
// rs.standby with no re-dial.
func (c *muxBwController) pumpLeg(ctx context.Context, rs *muxBwRouteState, pumpStart time.Time) {
	defer func() {
		_ = c.s.visor.StopPingRoute(PingRouteRef{PK: c.cfg.TargetPK, Index: rs.index}) //nolint:errcheck
	}()
	pumpConf := PingConf{
		PK:         c.cfg.TargetPK,
		Tries:      1,
		PcktSize:   c.cfg.PacketSizeKb,
		LocalRoute: c.cfg.LocalRoute,
		RouteIndex: rs.index,
	}
	kaConf := pumpConf
	kaConf.PcktSize = 1
	kaConf.Timeout = muxBwProbeTimeout

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if rs.standby.Load() {
			// Standby sends only a keepalive, which keeps the latency current for promotion.
			lat, err := c.s.visor.PingOnce(kaConf)
			if err == nil {
				rs.updateLatencyEWMA(lat)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(muxBwStandbyKeepalive):
			}
			continue
		}
		bytesSent, bytesRecvd, latency, err := c.s.visor.PingOnceWithEcho(pumpConf, true)
		if err != nil {
			if ctx.Err() == nil || rs.bytesSent.Load() == 0 {
				c.emit(&MuxBandwidthEvent_RouteFailure{
					RouteFailure: buildRouteFailureEvent(rs, err, pumpStart),
				})
			}
			c.s.log.Debugf("policy-bw: leg %d pump error: %v", rs.index, err)
			return
		}
		rs.bytesSent.Add(bytesSent)
		rs.bytesRecv.Add(bytesRecvd)
		rs.updateLatencyEWMA(latency)
	}
}

// controlLoop emits samples and applies on_tick actions. It is the only mutator of
// active/all and the tracker.
func (c *muxBwController) controlLoop(pumpCtx context.Context, pumpStart time.Time) {
	sampleTick := time.NewTicker(c.cfg.SampleInterval)
	defer sampleTick.Stop()
	tickInterval := c.tickInterval
	if tickInterval <= 0 {
		tickInterval = muxBwDefaultTickInterval
	}
	policyTick := time.NewTicker(tickInterval)
	defer policyTick.Stop()

	for {
		select {
		case <-pumpCtx.Done():
			return
		case <-sampleTick.C:
			sample := c.tracker.sample(c.active, time.Now(), pumpStart, true)
			c.emit(&MuxBandwidthEvent_Sample{Sample: sample})
		case <-policyTick.C:
			c.onTick(pumpCtx, pumpStart)
		}
	}
}

// snapshotLegs builds on_tick's LegInfo. Index shifts after drops, so TransportID is the
// intermediate PK (route index if direct).
func (c *muxBwController) snapshotLegs() []policy.LegInfo {
	legs := make([]policy.LegInfo, 0, len(c.active))
	for i, r := range c.active {
		tid := r.intermediatePK
		if tid == "" {
			tid = "idx:" + strconv.Itoa(r.index)
		}
		hops := make([]string, 0, len(r.fwdHops))
		for _, h := range r.fwdHops {
			if h.To != "" {
				hops = append(hops, h.To)
			}
		}
		legs = append(legs, policy.LegInfo{
			Index:       i,
			Kind:        r.transportKind,
			TransportID: tid,
			LatencyMs:   r.latencyMs(),
			Alive:       r.activeFlag.Load(),
			Standby:     r.standby.Load(),
			// mux-bw legs are symmetric, never forward-only direct.
			Direct:    false,
			Flipped:   false,
			SentBytes: r.bytesSent.Load(),
			RecvBytes: r.bytesRecv.Load(),
			Hops:      hops,
		})
	}
	return legs
}

// onTick fires the engine's on_tick hook and applies the RotationAction.
func (c *muxBwController) onTick(pumpCtx context.Context, pumpStart time.Time) {
	legs := c.snapshotLegs()
	if len(legs) == 0 {
		return
	}
	action, err := c.engine.OnTick(pumpCtx, c.routingContext(), legs)
	if err != nil {
		c.s.log.Debugf("policy-bw: on_tick error: %v", err)
		return
	}
	c.applyRotation(pumpCtx, action, pumpStart)
}

// applyRotation applies promote and demote, then drops, then a best-effort add, in the order
// of pkg/router/route_group.go. Indices refer to the snapshot.
func (c *muxBwController) applyRotation(pumpCtx context.Context, action policy.RotationAction, pumpStart time.Time) {
	elapsed := func() int64 { return time.Since(pumpStart).Nanoseconds() }

	// Promote before demote, so one tick never leaves no selectable leg.
	for _, idx := range action.PromoteFromStandby {
		if r := c.legAt(idx); r != nil && r.standby.Load() {
			r.standby.Store(false)
			c.emitLifecycle("promoted", r, "active", elapsed())
		}
	}
	for _, idx := range action.DemoteToStandby {
		// Never park the last active (non-standby) leg — a run must always
		// have a pumping leg, matching routeMux's "leg 0 is never standby".
		if r := c.legAt(idx); r != nil && !r.standby.Load() && c.activePumpCount() > 1 {
			r.standby.Store(true)
			c.emitLifecycle("demoted", r, "standby", elapsed())
		}
	}

	// Cancel and remove dropped legs, never the last alive one. The kept slice is fresh to avoid
	// aliasing.
	if len(action.DropLegs) > 0 {
		toDrop := map[int]struct{}{}
		for _, idx := range action.DropLegs {
			if idx >= 0 && idx < len(c.active) {
				toDrop[idx] = struct{}{}
			}
		}
		alive := c.aliveCount()
		kept := make([]*muxBwRouteState, 0, len(c.active))
		for i, r := range c.active {
			if _, drop := toDrop[i]; drop && r.activeFlag.Load() && alive > 1 {
				if r.pumpCancel != nil {
					r.pumpCancel()
				}
				r.activeFlag.Store(false)
				alive--
				c.emitLifecycle("dropped", r, "dropped", elapsed())
				continue
			}
			kept = append(kept, r)
		}
		c.active = kept
	}

	if action.AddLeg {
		c.addLeg(pumpCtx, action.ExcludeHops, pumpStart)
	}
}

// legAt returns the active leg at snapshot position idx, or nil if out of range
// (a stale index from a snapshot the mutation already invalidated).
func (c *muxBwController) legAt(idx int) *muxBwRouteState {
	if idx < 0 || idx >= len(c.active) {
		return nil
	}
	return c.active[idx]
}

// aliveCount counts active-set legs whose pump goroutine is still running.
func (c *muxBwController) aliveCount() int {
	n := 0
	for _, r := range c.active {
		if r.activeFlag.Load() {
			n++
		}
	}
	return n
}

// activePumpCount counts active-set legs that are actually pumping (alive and
// not parked on warm standby) — the count a demote must keep >= 1.
func (c *muxBwController) activePumpCount() int {
	n := 0
	for _, r := range c.active {
		if r.activeFlag.Load() && !r.standby.Load() {
			n++
		}
	}
	return n
}

// addLeg adds one disjoint route that avoids current intermediates and excludeHops. A failed
// plan or setup is logged and changes nothing.
func (c *muxBwController) addLeg(pumpCtx context.Context, excludeHops []string, pumpStart time.Time) {
	exclude := map[string]struct{}{}
	for _, h := range excludeHops {
		exclude[h] = struct{}{}
	}
	for _, r := range c.active {
		if r.intermediatePK != "" {
			exclude[r.intermediatePK] = struct{}{}
		}
	}

	// Ask for more candidates than we have legs so at least one avoids the
	// exclude set even after the planner drops overlapping ones.
	want := len(c.active) + len(exclude) + 2
	plans, err := c.s.muxBwPlanDisjointRoutes(pumpCtx, c.cfg.TargetPK, c.cfg.MinHops, defaultMuxBwMaxHops, want)
	if err != nil || len(plans) == 0 {
		c.s.log.Debugf("policy-bw: add-leg planning yielded nothing (%v); keeping leg set", err)
		return
	}
	var chosen *muxBwRoutePlan
	for i := range plans {
		p := &plans[i]
		if len(p.forward) == 0 {
			continue
		}
		overlap := false
		for _, h := range p.forward {
			if _, bad := exclude[h.To]; bad && h.To != "" {
				overlap = true
				break
			}
		}
		if !overlap {
			chosen = p
			break
		}
	}
	if chosen == nil {
		c.s.log.Debugf("policy-bw: add-leg found no disjoint path; keeping leg set")
		return
	}

	rs := &muxBwRouteState{index: c.nextIndex, fwdHops: chosen.forward, revHops: chosen.reverse}
	c.nextIndex++
	c.s.muxBwSetupRoute(pumpCtx, c.cfg, rs, muxBwDropRouteEstablished(c.emit))
	if !rs.established.Load() {
		c.s.log.Debugf("policy-bw: add-leg setup failed for index %d; keeping leg set", rs.index)
		return
	}
	rs.activeFlag.Store(true)
	c.all = append(c.all, rs)
	c.active = append(c.active, rs)
	c.spawnPump(pumpCtx, rs, pumpStart)
	c.emitLifecycle("added", rs, "active", time.Since(pumpStart).Nanoseconds())
}

// emitLifecycle emits a MuxLegLifecycle event onto the stream.
func (c *muxBwController) emitLifecycle(event string, rs *muxBwRouteState, gate string, elapsedNs int64) {
	c.emit(&MuxBandwidthEvent_LegLifecycle{LegLifecycle: &MuxLegLifecycle{
		Event:          event,
		RouteIndex:     int32(rs.index), //nolint:gosec // route index fits int32
		GateState:      gate,
		IntermediatePk: rs.intermediatePK,
		TransportKind:  rs.transportKind,
		ElapsedNs:      elapsedNs,
	}})
}

// totals sums the bytes pumped by EVERY leg the run ever had (including legs
// later dropped — their traffic really happened). Read after controlLoop exits.
func (c *muxBwController) totals() (sent, recv uint64) {
	for _, r := range c.all {
		sent += r.bytesSent.Load()
		recv += r.bytesRecv.Load()
	}
	return sent, recv
}

// peaks returns the peak instant send/recv rates the sampler observed.
func (c *muxBwController) peaks() (send, recv float64) {
	if c.tracker == nil {
		return 0, 0
	}
	return c.tracker.peakSend, c.tracker.peakRecv
}
