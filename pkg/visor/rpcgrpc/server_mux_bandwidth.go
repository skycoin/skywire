// Package rpcgrpc pkg/visor/rpcgrpc/server_mux_bandwidth.go c3-vis-core
// StreamMuxBandwidth pumps N parallel routes to test whether their sum beats one direct
// transport. Pump, sampler and probe goroutines share one event channel and one sender.
package rpcgrpc

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	routeFinder "github.com/skycoin/skywire/pkg/deployment/rf/store"
	"github.com/skycoin/skywire/pkg/routing"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// Defaults for unset MuxBandwidthRequest fields.
const (
	defaultMuxBwRoutes         = 1
	defaultMuxBwDuration       = 30 * time.Second
	defaultMuxBwPacketSizeKb   = 32
	defaultMuxBwSetupTimeout   = 30 * time.Second
	defaultMuxBwProbeInterval  = 100 * time.Millisecond
	defaultMuxBwSampleInterval = 1 * time.Second
	muxBwEventChannelCapacity  = 256
	// muxBwProbeTimeout caps one RTT probe so it cannot hold the pump WaitGroup past the window.
	muxBwProbeTimeout = 5 * time.Second
	// defaultMuxBwMaxHops caps the route BFS depth, matching StreamCalcRoutes' default.
	defaultMuxBwMaxHops = 5
	// muxBwWarmupDuration warms routes before measuring, so the idle baseline is not cold routes
	// with dropped or slow packets.
	muxBwWarmupDuration = 5 * time.Second
)

// muxBwCfg is the normalized request. Pass this around inside the
// handler instead of the raw proto.
type muxBwCfg struct {
	TargetPK             cipher.PubKey
	Routes               int
	Duration             time.Duration
	PacketSizeKb         int
	MinHops              int
	SetupTimeout         time.Duration
	ProbeRTT             bool
	ProbeInterval        time.Duration
	SampleInterval       time.Duration
	LocalRoute           bool
	IdleBaselineDuration time.Duration // 0 = no pre-pump idle probe phase
	// RoutingPolicy names the policy engine (preset:<name>, @file.wasm, @file.star or inline).
	// Empty is the pure baseline.
	RoutingPolicy string
	// PolicyApp is the app name presets see in RoutingContext.App, defaulting to skysocks-client.
	PolicyApp string
	// CliOverrides carries --override key=value flags to the presets. Empty keeps their
	// defaults.
	CliOverrides map[string]string
}

func normalizeMuxBwRequest(req *MuxBandwidthRequest) (muxBwCfg, error) {
	var c muxBwCfg
	if err := c.TargetPK.Set(req.TargetPk); err != nil {
		return c, fmt.Errorf("invalid target_pk: %w", err)
	}
	c.Routes = int(req.Routes)
	c.Duration = time.Duration(req.DurationNs)
	c.PacketSizeKb = int(req.PacketSizeKb)
	c.MinHops = int(req.MinHops)
	c.SetupTimeout = time.Duration(req.SetupTimeoutNs)
	c.ProbeRTT = req.ProbeRtt
	c.ProbeInterval = time.Duration(req.ProbeIntervalNs)
	c.SampleInterval = time.Duration(req.SampleIntervalNs)
	c.LocalRoute = req.LocalRoute
	c.IdleBaselineDuration = time.Duration(req.IdleBaselineDurationNs)
	c.RoutingPolicy = req.RoutingPolicy
	c.PolicyApp = req.PolicyApp
	c.CliOverrides = req.CliOverrides
	if c.RoutingPolicy != "" && c.PolicyApp == "" {
		c.PolicyApp = "skysocks-client"
	}

	// The idle baseline needs probes, so force ProbeRTT on.
	if c.IdleBaselineDuration > 0 {
		c.ProbeRTT = true
	}

	if c.Routes <= 0 {
		c.Routes = defaultMuxBwRoutes
	}
	if c.Duration <= 0 {
		c.Duration = defaultMuxBwDuration
	}
	if c.PacketSizeKb <= 0 {
		c.PacketSizeKb = defaultMuxBwPacketSizeKb
	}
	if c.SetupTimeout <= 0 {
		c.SetupTimeout = defaultMuxBwSetupTimeout
	}
	if c.ProbeInterval <= 0 {
		c.ProbeInterval = defaultMuxBwProbeInterval
	}
	if c.SampleInterval <= 0 {
		c.SampleInterval = defaultMuxBwSampleInterval
	}
	return c, nil
}

// muxBwRouteState holds per-route counters, owned by its pump and read by the sampler.
type muxBwRouteState struct {
	index       int
	established atomic.Bool
	bytesSent   atomic.Uint64
	bytesRecv   atomic.Uint64
	// activeFlag flips false when the goroutine exits (success or
	// failure). The sampler reads this to compute active_routes.
	activeFlag atomic.Bool
	// fwdHops and revHops pin this route to a planned disjoint path. Empty means finder dial.
	fwdHops []RouteHopInfo
	revHops []RouteHopInfo
	// First hop's `to` (empty if direct) and transport type. They are written in setup before
	// the sampler starts, so plain fields are race-free.
	intermediatePK string
	transportKind  string

	// Policy-bw only. A standby leg is kept alive by PingOnce but not byte-pumped.
	standby atomic.Bool
	// latencyNsEWMA is the leg's smoothed round-trip in ns (0 = none), which the adaptive
	// presets evict on.
	latencyNsEWMA atomic.Int64
	// pumpCancel cancels only this leg's pump, so one leg can be dropped.
	pumpCancel context.CancelFunc
}

// muxBwEWMAAlpha weights the newest latency sample, tracking changes while damping spikes.
const muxBwEWMAAlpha = 0.3

// updateLatencyEWMA folds a sample into the EWMA, the first one seeding it. A lost
// compare-and-swap drops one sample, which is harmless.
func (rs *muxBwRouteState) updateLatencyEWMA(sample time.Duration) {
	if sample <= 0 {
		return
	}
	prev := rs.latencyNsEWMA.Load()
	if prev == 0 {
		rs.latencyNsEWMA.Store(sample.Nanoseconds())
		return
	}
	next := int64(muxBwEWMAAlpha*float64(sample.Nanoseconds()) + (1-muxBwEWMAAlpha)*float64(prev))
	rs.latencyNsEWMA.Store(next)
}

// latencyMs returns the leg's EWMA latency rounded to whole milliseconds
// (0 = unknown), for the MuxLegSample / LegInfo wire.
func (rs *muxBwRouteState) latencyMs() int {
	ns := rs.latencyNsEWMA.Load()
	if ns <= 0 {
		return 0
	}
	return int(time.Duration(ns).Milliseconds())
}

// StreamMuxBandwidth is the canonical implementation of the RPC.
// See ping.proto for the wire contract.
func (s *PingServer) StreamMuxBandwidth(req *MuxBandwidthRequest, stream PingService_StreamMuxBandwidthServer) error {
	ctx := stream.Context()
	cfg, err := normalizeMuxBwRequest(req)
	if err != nil {
		return s.sendMuxBwError(stream, "invalid_request", err.Error())
	}

	// Event channel + sender goroutine — same shape as the
	// ping-tree handler so the operational properties match.
	eventCh := make(chan *MuxBandwidthEvent, muxBwEventChannelCapacity)
	sendErrCh := make(chan error, 1)
	go muxBwSender(stream, eventCh, sendErrCh)

	emit := func(payload isMuxBandwidthEvent_Payload) {
		ev := &MuxBandwidthEvent{
			TimestampNs: time.Now().UnixNano(),
			Payload:     payload,
		}
		select {
		case eventCh <- ev:
		case <-ctx.Done():
		}
	}

	// Policy-bw only. decide_route picks leg count and min-hops. ctrl stays nil on the baseline.
	var ctrl *muxBwController
	if cfg.RoutingPolicy != "" {
		var perr error
		ctrl, perr = s.newMuxBwController(&cfg, emit)
		if perr != nil {
			return s.sendMuxBwError(stream, "policy_load", perr.Error())
		}
		defer ctrl.close()
		ctrl.decideAtDial(ctx) // mutates cfg.Routes / cfg.MinHops in place
	}

	// Pre-plan disjoint routes, or each leg gets the finder's one best path. If planning fails,
	// fall back to the finder dial.
	plans, planErr := s.muxBwPlanDisjointRoutes(ctx, cfg.TargetPK, cfg.MinHops, defaultMuxBwMaxHops, cfg.Routes)
	if planErr != nil {
		s.log.Debugf("StreamMuxBandwidth: disjoint route planning failed (%v); falling back to finder dial", planErr)
		plans = nil
	}

	// Dial fewer routes if fewer are disjoint. Done still reports cfg.Routes as requested.
	numRoutes := cfg.Routes
	if len(plans) > 0 && len(plans) < numRoutes {
		numRoutes = len(plans)
	}

	// Phase 1 dials all routes in parallel. Failed ones are not pumped, and the pump clock
	// starts after every setup has finished.
	routes := make([]*muxBwRouteState, numRoutes)
	for i := 0; i < numRoutes; i++ {
		routes[i] = &muxBwRouteState{index: i}
		if i < len(plans) {
			routes[i].fwdHops = plans[i].forward
			routes[i].revHops = plans[i].reverse
		}
	}

	// The probe has its own route, since the pump clears conn deadlines and left the probe
	// blocked forever. It stays out of `routes`.
	var probeRoute *muxBwRouteState
	if cfg.ProbeRTT {
		probeRoute = &muxBwRouteState{index: cfg.Routes}
	}

	setupWg := &sync.WaitGroup{}
	setupStart := time.Now()
	for i := range routes {
		setupWg.Add(1)
		go func(rs *muxBwRouteState) {
			defer setupWg.Done()
			s.muxBwSetupRoute(ctx, &cfg, rs, emit)
		}(routes[i])
	}
	if probeRoute != nil {
		setupWg.Add(1)
		go func(rs *muxBwRouteState) {
			defer setupWg.Done()
			// Suppress this route's RouteEstablished so the dedicated probe
			// route stays invisible in the route list / counts.
			s.muxBwSetupRoute(ctx, &cfg, rs, muxBwDropRouteEstablished(emit))
		}(probeRoute)
	}
	setupWg.Wait()
	setupTotal := time.Since(setupStart)

	// Count how many routes actually came up.
	establishedCount := 0
	for _, r := range routes {
		if r.established.Load() {
			establishedCount++
			r.activeFlag.Store(true)
		}
	}
	if establishedCount == 0 {
		emit(&MuxBandwidthEvent_Done{Done: &MuxBandwidthDone{
			RoutesRequested:   int32(cfg.Routes), //nolint:gosec
			RoutesEstablished: 0,
			SetupTotalNs:      setupTotal.Nanoseconds(),
			TerminationReason: "all_routes_failed",
		}})
		close(eventCh)
		return <-sendErrCh
	}

	// Warm up all routes and discard the data. Do not use muxBwPumpRoute, whose defer closes the
	// route, and do not touch byte counters.
	if cfg.ProbeRTT {
		warmCtx, warmCancel := context.WithTimeout(ctx, muxBwWarmupDuration)
		warmWg := &sync.WaitGroup{}
		warmRoute := func(index int, echo bool) {
			defer warmWg.Done()
			conf := PingConf{
				PK:         cfg.TargetPK,
				Tries:      1,
				PcktSize:   cfg.PacketSizeKb,
				LocalRoute: cfg.LocalRoute,
				RouteIndex: index,
			}
			for warmCtx.Err() == nil {
				if echo {
					_, _, _, _ = s.visor.PingOnceWithEcho(conf, true) //nolint:errcheck
				} else {
					probeConf := conf
					probeConf.PcktSize = 1
					probeConf.Timeout = muxBwProbeTimeout
					_, _ = s.visor.PingOnce(probeConf) //nolint:errcheck
				}
			}
		}
		for _, r := range routes {
			if r.established.Load() {
				warmWg.Add(1)
				go warmRoute(r.index, true)
			}
		}
		if probeRoute != nil && probeRoute.established.Load() {
			warmWg.Add(1)
			go warmRoute(probeRoute.index, false)
		}
		warmWg.Wait()
		warmCancel()
	}

	// Optional idle-baseline probe, run without pumps and finished before they start, so
	// queueing delay is loaded minus idle.
	idleProbeSamples := make([]int64, 0)
	var idleProbesMu sync.Mutex
	if cfg.IdleBaselineDuration > 0 && probeRoute != nil && probeRoute.established.Load() {
		// Idle and loaded phases share one probe route, so they compare identical paths.
		idleCtx, idleCancel := context.WithTimeout(ctx, cfg.IdleBaselineDuration)
		idleStart := time.Now()
		idleWg := &sync.WaitGroup{}
		idleWg.Go(func() {
			s.muxBwProbeLoop(idleCtx, &cfg, probeRoute.index, idleStart, &idleProbesMu, &idleProbeSamples, emit)
		})
		idleWg.Wait()
		idleCancel()
	}

	// Phase 2 pumps each route with the sampler and optional probe, all through emit.
	pumpStart := time.Now()
	pumpCtx, pumpCancel := context.WithTimeout(ctx, cfg.Duration)
	defer pumpCancel()

	// Sampler tracks peaks for the Done event.
	peakSend, peakRecv := 0.0, 0.0
	probeSamples := make([]int64, 0, int(cfg.Duration/cfg.ProbeInterval)+1)
	var probesMu sync.Mutex

	pumpWg := &sync.WaitGroup{}
	if ctrl != nil {
		// The policy controller owns the pumps, sampling and on_tick, replacing both baseline paths.
		ctrl.startPumps(pumpCtx, routes, pumpStart, pumpWg)
		pumpWg.Go(func() {
			ctrl.controlLoop(pumpCtx, pumpStart)
		})
	} else {
		for _, r := range routes {
			if !r.established.Load() {
				continue
			}
			pumpWg.Add(1)
			go func(rs *muxBwRouteState) {
				defer pumpWg.Done()
				defer rs.activeFlag.Store(false)
				s.muxBwPumpRoute(pumpCtx, &cfg, rs, pumpStart, emit)
			}(r)
		}

		// Sampler.
		pumpWg.Go(func() {
			s.muxBwSamplerLoop(pumpCtx, &cfg, routes, pumpStart, &peakSend, &peakRecv, emit)
		})
	}

	// The probe uses its own route so pumps cannot clear its read deadline. It is skipped if
	// that route failed setup.
	if cfg.ProbeRTT && probeRoute != nil && probeRoute.established.Load() {
		pumpWg.Add(1)
		go func(idx int) {
			defer pumpWg.Done()
			s.muxBwProbeLoop(pumpCtx, &cfg, idx, pumpStart, &probesMu, &probeSamples, emit)
		}(probeRoute.index)
	}

	pumpWg.Wait()
	pumpDuration := time.Since(pumpStart)

	// The policy path sums every leg it ever had, since dropped legs' bytes are real traffic.
	var totalSent, totalRecv uint64
	if ctrl != nil {
		totalSent, totalRecv = ctrl.totals()
		peakSend, peakRecv = ctrl.peaks()
	} else {
		for _, r := range routes {
			totalSent += r.bytesSent.Load()
			totalRecv += r.bytesRecv.Load()
		}
	}
	pumpSec := pumpDuration.Seconds()
	avgSendBps := 0.0
	avgRecvBps := 0.0
	if pumpSec > 0 {
		avgSendBps = float64(totalSent*8) / pumpSec
		avgRecvBps = float64(totalRecv*8) / pumpSec
	}

	// RTT stats over loaded probes (during the pump).
	probesMu.Lock()
	probeCount := len(probeSamples)
	probeAvg, probeP50, probeP99, probeJitter := aggregatePingSamples(int64ToFloat(probeSamples))
	probesMu.Unlock()

	// RTT stats over idle probes (Phase 1.5 baseline). Zero when no
	// idle-baseline phase ran.
	idleProbesMu.Lock()
	idleCount := len(idleProbeSamples)
	idleAvg, idleP50, idleP99, idleJitter := aggregatePingSamples(int64ToFloat(idleProbeSamples))
	idleProbesMu.Unlock()

	terminationReason := "duration"
	if ctx.Err() != nil {
		terminationReason = "context_cancel"
	}

	emit(&MuxBandwidthEvent_Done{Done: &MuxBandwidthDone{
		TotalBytesSent:     totalSent,
		TotalBytesReceived: totalRecv,
		WallTimeNs:         (setupTotal + pumpDuration).Nanoseconds(),
		PumpTimeNs:         pumpDuration.Nanoseconds(),
		AvgSendBps:         avgSendBps,
		AvgRecvBps:         avgRecvBps,
		PeakSendBps:        peakSend,
		PeakRecvBps:        peakRecv,
		RoutesRequested:    int32(cfg.Routes),       //nolint:gosec
		RoutesEstablished:  int32(establishedCount), //nolint:gosec
		SetupTotalNs:       setupTotal.Nanoseconds(),
		ProbeCount:         int32(probeCount), //nolint:gosec
		ProbeAvgNs:         probeAvg,
		ProbeP50Ns:         probeP50,
		ProbeP99Ns:         probeP99,
		ProbeJitterNs:      probeJitter,
		IdleProbeCount:     int32(idleCount), //nolint:gosec
		IdleProbeAvgNs:     idleAvg,
		IdleProbeP50Ns:     idleP50,
		IdleProbeP99Ns:     idleP99,
		IdleProbeJitterNs:  idleJitter,
		TerminationReason:  terminationReason,
	}})

	close(eventCh)
	return <-sendErrCh
}

// muxBwDropRouteEstablished swallows RouteEstablished, so the probe route is not listed.
func muxBwDropRouteEstablished(emit func(isMuxBandwidthEvent_Payload)) func(isMuxBandwidthEvent_Payload) {
	return func(p isMuxBandwidthEvent_Payload) {
		if _, ok := p.(*MuxBandwidthEvent_RouteEstablished); ok {
			return
		}
		emit(p)
	}
}

// muxBwRoutePlan is one planned disjoint route, forward and reverse.
type muxBwRoutePlan struct {
	forward []RouteHopInfo
	reverse []RouteHopInfo
}

// muxBwPlanDisjointRoutes picks up to count routes with distinct intermediates. It may
// return fewer, and errors only when there is no graph.
func (s *PingServer) muxBwPlanDisjointRoutes(
	ctx context.Context,
	dstPK cipher.PubKey,
	minHops, maxHops, count int,
) ([]muxBwRoutePlan, error) {
	if count <= 0 {
		return nil, nil
	}
	if minHops < 0 {
		minHops = 0
	}
	if maxHops <= 0 {
		maxHops = defaultMuxBwMaxHops
	}

	srcPK := s.visor.LocalPK()
	entries, err := s.visor.FetchAllTransportEntries(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch transports: %w", err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no transport entries available")
	}

	// Transport kind and measured throughput, to rank candidates by quality and not BFS order.
	tpTypes := make(map[string]string, len(entries))
	tpThroughput := make(map[string]float64, len(entries))
	for _, e := range entries {
		if e != nil {
			tpTypes[e.ID.String()] = string(e.Type)
			tpThroughput[e.ID.String()] = e.ThroughputBps
		}
	}

	graph, err := routeFinder.NewGraphWithDepth(ctx, newCalcMemStore(entries), srcPK, maxHops)
	if err != nil {
		return nil, fmt.Errorf("build graph: %w", err)
	}

	// Rank a capped candidate pool by transport cost before the disjoint selection.
	type muxBwCandidate struct {
		plan  muxBwRoutePlan
		inter []cipher.PubKey
		cost  float64
		hops  int
	}
	const muxBwCandidateCap = 128
	candidates := make([]muxBwCandidate, 0, muxBwCandidateCap)
	streamErr := graph.StreamRoutesWithCap(ctx, srcPK, dstPK, minHops, maxHops, routeFinder.DefaultMaxBFSQueue,
		func(r routing.Route) bool {
			fwd := muxBwRoutingHopsToInfo(r.Hops, tpTypes)
			candidates = append(candidates, muxBwCandidate{
				plan:  muxBwRoutePlan{forward: fwd, reverse: muxBwReverseHops(fwd)},
				inter: muxBwIntermediates(r, srcPK, dstPK),
				cost:  muxBwRouteCostMs(r.Hops, tpTypes, tpThroughput),
				hops:  len(r.Hops),
			})
			return len(candidates) < muxBwCandidateCap
		})
	// ErrRouteNotFound after emitting ≥1 route is a clean end-of-search,
	// not a failure — same translation StreamCalcRoutes applies.
	if streamErr != nil && (len(candidates) == 0 || streamErr != routeFinder.ErrRouteNotFound) {
		return nil, streamErr
	}

	// Cheapest (fastest transports) first; break ties toward fewer hops. Stable
	// so equal-cost routes keep BFS order (shortest-first) as the sub-tie-break.
	slices.SortStableFunc(candidates, func(a, b muxBwCandidate) int {
		return cmp.Or(
			cmp.Compare(a.cost, b.cost),
			cmp.Compare(a.hops, b.hops),
		)
	})

	plans := make([]muxBwRoutePlan, 0, count)
	usedInter := make(map[cipher.PubKey]struct{})
	for _, c := range candidates {
		overlap := false
		for _, pk := range c.inter {
			if _, seen := usedInter[pk]; seen {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		plans = append(plans, c.plan)
		for _, pk := range c.inter {
			usedInter[pk] = struct{}{}
		}
		if len(plans) >= count {
			break
		}
	}
	return plans, nil
}

// muxBwRouteCostMs sums per-hop cost, preferring measured throughput over the type prior.
// Keep in sync with pkg/router.transportCostMs (PR #3989).
func muxBwRouteCostMs(hops []routing.Hop, tpTypes map[string]string, tpThroughput map[string]float64) float64 {
	var total float64
	for _, h := range hops {
		id := h.TpID.String()
		total += muxBwTransportCostMs(tpTypes[id], tpThroughput[id])
	}
	return total
}

// muxBwTransportCostMs is the per-hop cost, mirroring pkg/router.transportCostMs (PR #3989).
func muxBwTransportCostMs(tpType string, throughputBps float64) float64 {
	if throughputBps > 0 {
		switch {
		case throughputBps >= 5_000_000:
			return 0
		case throughputBps >= 1_250_000:
			return 25
		case throughputBps >= 250_000:
			return 100
		case throughputBps >= 50_000:
			return 250
		default:
			return 400 // measured slow — worse than the webrtc prior
		}
	}
	switch tptypes.Type(tpType) {
	case tptypes.STCPR, tptypes.QUIC, tptypes.QUICLegacy, tptypes.QUICLegacy2:
		return 0
	case tptypes.SUDPH:
		return 25
	case tptypes.STCP:
		return 50
	case tptypes.WT, tptypes.WTLegacy, tptypes.WS, tptypes.WSLegacy:
		return 150
	case tptypes.WEBRTC:
		return 300
	case tptypes.DMSG:
		return 400
	default:
		return 100 // unknown type — mild penalty, below webrtc
	}
}

// muxBwIntermediates returns the distinct PKs of a route other than src and dst.
func muxBwIntermediates(r routing.Route, src, dst cipher.PubKey) []cipher.PubKey {
	seen := make(map[cipher.PubKey]struct{})
	out := make([]cipher.PubKey, 0, len(r.Hops))
	for _, h := range r.Hops {
		for _, pk := range [2]cipher.PubKey{h.From, h.To} {
			if pk == src || pk == dst {
				continue
			}
			if _, ok := seen[pk]; ok {
				continue
			}
			seen[pk] = struct{}{}
			out = append(out, pk)
		}
	}
	return out
}

// muxBwRoutingHopsToInfo converts hops for explicit dialing. TpType is kept for telemetry,
// since the explicit dial leaves RouteHopDetails empty.
func muxBwRoutingHopsToInfo(hops []routing.Hop, tpTypes map[string]string) []RouteHopInfo {
	out := make([]RouteHopInfo, 0, len(hops))
	for _, h := range hops {
		id := h.TpID.String()
		out = append(out, RouteHopInfo{
			TpID:   id,
			From:   h.From.String(),
			To:     h.To.String(),
			TpType: tpTypes[id],
		})
	}
	return out
}

// muxBwReverseHops reverses a hop list and swaps From and To, as `route calc` does.
func muxBwReverseHops(fwd []RouteHopInfo) []RouteHopInfo {
	rev := make([]RouteHopInfo, len(fwd))
	for i, h := range fwd {
		rev[len(fwd)-1-i] = RouteHopInfo{TpID: h.TpID, From: h.To, To: h.From, TpType: h.TpType}
	}
	return rev
}

// muxBwSetupRoute dials one route and emits RouteEstablished. Each route needs its own
// RouteIndex, or parallel dials to one PK overwrite each other.
func (s *PingServer) muxBwSetupRoute(
	ctx context.Context,
	cfg *muxBwCfg,
	rs *muxBwRouteState,
	emit func(isMuxBandwidthEvent_Payload),
) {
	conf := PingConf{
		PK:             cfg.TargetPK,
		Tries:          1,
		PcktSize:       cfg.PacketSizeKb,
		LocalRoute:     cfg.LocalRoute,
		RouteIndex:     rs.index,
		MinHops:        cfg.MinHops, // enforce --min-hops at the router-finder layer
		SetupTimeoutNs: cfg.SetupTimeout.Nanoseconds(),
	}
	// A planned path is dialed directly, which keeps routes disjoint. It beats MinHops.
	if len(rs.fwdHops) > 0 && len(rs.revHops) > 0 {
		conf.ForwardHops = rs.fwdHops
		conf.ReverseHops = rs.revHops
	}
	setupCtx, cancel := context.WithTimeout(ctx, cfg.SetupTimeout)
	defer cancel()

	setupStart := time.Now()
	dialDone := make(chan error, 1)
	go func() {
		dialDone <- s.visor.DialPing(conf)
	}()

	var dialErr error
	select {
	case err := <-dialDone:
		dialErr = err
	case <-setupCtx.Done():
		dialErr = fmt.Errorf("setup timeout after %s", cfg.SetupTimeout)
	}

	setupLatency := time.Since(setupStart)

	ev := &MuxRouteEstablished{
		RouteIndex:     int32(rs.index), //nolint:gosec
		SetupLatencyNs: setupLatency.Nanoseconds(),
	}
	if dialErr != nil {
		ev.Failed = true
		ev.SetupErr = dialErr.Error()
	} else {
		rs.established.Store(true)
		// Report this route's own hops, so consumers can check route diversity.
		ref := PingRouteRef{PK: cfg.TargetPK, Index: rs.index}
		// Explicit-hops dials record no details, so fall back to the plan hops.
		type hopTuple struct{ tpID, from, to, tpType string }
		var hopTuples []hopTuple
		for _, h := range s.visor.GetPingRouteDetailsAt(ref) {
			hopTuples = append(hopTuples, hopTuple{h.TpID, h.From, h.To, h.TpType})
		}
		if len(hopTuples) == 0 {
			for _, h := range rs.fwdHops {
				hopTuples = append(hopTuples, hopTuple{h.TpID, h.From, h.To, h.TpType})
			}
		}
		for _, h := range hopTuples {
			ev.Hops = append(ev.Hops, &RouteHop{
				TpId:   h.tpID,
				From:   h.from,
				To:     h.to,
				TpType: h.tpType,
			})
		}
		// The leg's identity comes from its first hop. A direct route has no intermediate.
		if len(hopTuples) > 0 {
			rs.transportKind = hopTuples[0].tpType
			if len(hopTuples) > 1 {
				rs.intermediatePK = hopTuples[0].to
			}
		}
	}
	emit(&MuxBandwidthEvent_RouteEstablished{RouteEstablished: ev})
}

// muxBwPumpRoute pumps one route until ctx or the duration ends, counting bytes atomically.
func (s *PingServer) muxBwPumpRoute(
	ctx context.Context,
	cfg *muxBwCfg,
	rs *muxBwRouteState,
	pumpStart time.Time,
	emit func(isMuxBandwidthEvent_Payload),
) {
	conf := PingConf{
		PK:         cfg.TargetPK,
		Tries:      1,
		PcktSize:   cfg.PacketSizeKb,
		LocalRoute: cfg.LocalRoute,
		RouteIndex: rs.index,
	}
	defer func() {
		// Close only this route's conn, or the other pumps lose theirs.
		_ = s.visor.StopPingRoute(PingRouteRef{PK: cfg.TargetPK, Index: rs.index}) //nolint:errcheck
	}()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		bytesSent, bytesRecvd, _, err := s.visor.PingOnceWithEcho(conf, true)
		if err != nil {
			// Report one route's failure without ending the run. Also report when no byte ever moved,
			// even if ctx has expired.
			if ctx.Err() == nil || rs.bytesSent.Load() == 0 {
				emit(&MuxBandwidthEvent_RouteFailure{
					RouteFailure: buildRouteFailureEvent(rs, err, pumpStart),
				})
			}
			s.log.Debugf("StreamMuxBandwidth: route %d pump error: %v", rs.index, err)
			return
		}
		rs.bytesSent.Add(bytesSent)
		rs.bytesRecv.Add(bytesRecvd)
	}
}

// buildRouteFailureEvent builds a MuxRouteFailure stamped with elapsed time. It is separate
// so tests need no mocks.
func buildRouteFailureEvent(rs *muxBwRouteState, err error, pumpStart time.Time) *MuxRouteFailure {
	return &MuxRouteFailure{
		RouteIndex:                 int32(rs.index), //nolint:gosec // route index fits int32
		ErrorMessage:               err.Error(),
		BytesSentBeforeFailure:     rs.bytesSent.Load(),
		BytesReceivedBeforeFailure: rs.bytesRecv.Load(),
		ElapsedNs:                  time.Since(pumpStart).Nanoseconds(),
	}
}

// muxBwSamplerLoop emits a sample every SampleInterval and tracks peak throughput.
func (s *PingServer) muxBwSamplerLoop(
	ctx context.Context,
	cfg *muxBwCfg,
	routes []*muxBwRouteState,
	pumpStart time.Time,
	peakSend, peakRecv *float64,
	emit func(isMuxBandwidthEvent_Payload),
) {
	ticker := time.NewTicker(cfg.SampleInterval)
	defer ticker.Stop()

	tracker := newMuxBwSampleTracker(pumpStart)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// The baseline passes includeLatency=false, since RTT comes from the probe route.
			sample := tracker.sample(routes, time.Now(), pumpStart, false)
			*peakSend = tracker.peakSend
			*peakRecv = tracker.peakRecv
			emit(&MuxBandwidthEvent_Sample{Sample: sample})
		}
	}
}

// muxBwSampleTracker keeps previous counters for instant rates, keyed by the leg's stable
// index since legs can be added or dropped.
type muxBwSampleTracker struct {
	lastSent, lastRecv uint64
	lastLeg            map[int]muxBwLegPrev
	peakSend, peakRecv float64
	lastTick           time.Time
}

type muxBwLegPrev struct{ sent, recv uint64 }

func newMuxBwSampleTracker(start time.Time) *muxBwSampleTracker {
	return &muxBwSampleTracker{lastLeg: map[int]muxBwLegPrev{}, lastTick: start}
}

// sample builds a MuxBandwidthSample and advances the tracker. includeLatency adds per-leg
// latency and standby. now is passed so tests can control it.
func (t *muxBwSampleTracker) sample(routes []*muxBwRouteState, now, pumpStart time.Time, includeLatency bool) *MuxBandwidthSample {
	elapsed := now.Sub(pumpStart)
	intervalSec := now.Sub(t.lastTick).Seconds()
	t.lastTick = now

	var totalSent, totalRecv uint64
	var activeRoutes int32
	legs := make([]*MuxLegSample, 0, len(routes))
	for _, r := range routes {
		legSent := r.bytesSent.Load()
		legRecv := r.bytesRecv.Load()
		totalSent += legSent
		totalRecv += legRecv
		alive := r.activeFlag.Load()
		if alive {
			activeRoutes++
		}

		prev := t.lastLeg[r.index]
		legInstSendBps := 0.0
		legInstRecvBps := 0.0
		if intervalSec > 0 {
			legInstSendBps = float64((legSent-prev.sent)*8) / intervalSec
			legInstRecvBps = float64((legRecv-prev.recv)*8) / intervalSec
		}
		t.lastLeg[r.index] = muxBwLegPrev{sent: legSent, recv: legRecv}

		leg := &MuxLegSample{
			RouteIndex:     int32(r.index), //nolint:gosec // route index fits int32
			IntermediatePk: r.intermediatePK,
			TransportKind:  r.transportKind,
			BytesSent:      int64(legSent), //nolint:gosec // pumped byte totals fit int64
			BytesRecv:      int64(legRecv), //nolint:gosec // pumped byte totals fit int64
			InstSendBps:    legInstSendBps,
			InstRecvBps:    legInstRecvBps,
			Alive:          alive,
		}
		if includeLatency {
			leg.LatencyMs = int32(r.latencyMs()) //nolint:gosec // latency ms fits int32
			leg.Standby = r.standby.Load()
		}
		legs = append(legs, leg)
	}

	instantSendBps := 0.0
	instantRecvBps := 0.0
	if intervalSec > 0 {
		instantSendBps = float64((totalSent-t.lastSent)*8) / intervalSec
		instantRecvBps = float64((totalRecv-t.lastRecv)*8) / intervalSec
	}
	if instantSendBps > t.peakSend {
		t.peakSend = instantSendBps
	}
	if instantRecvBps > t.peakRecv {
		t.peakRecv = instantRecvBps
	}
	t.lastSent, t.lastRecv = totalSent, totalRecv

	avgSendBps := 0.0
	avgRecvBps := 0.0
	elapsedSec := elapsed.Seconds()
	if elapsedSec > 0 {
		avgSendBps = float64(totalSent*8) / elapsedSec
		avgRecvBps = float64(totalRecv*8) / elapsedSec
	}

	return &MuxBandwidthSample{
		ElapsedNs:      elapsed.Nanoseconds(),
		BytesSent:      totalSent,
		BytesReceived:  totalRecv,
		InstantSendBps: instantSendBps,
		InstantRecvBps: instantRecvBps,
		AvgSendBps:     avgSendBps,
		AvgRecvBps:     avgRecvBps,
		ActiveRoutes:   activeRoutes,
		Legs:           legs,
	}
}

// muxBwProbeLoop probes RTT during the pump and collects samples into probesOut for Done.
func (s *PingServer) muxBwProbeLoop(
	ctx context.Context,
	cfg *muxBwCfg,
	routeIndex int,
	pumpStart time.Time,
	probesMu *sync.Mutex,
	probesOut *[]int64,
	emit func(isMuxBandwidthEvent_Payload),
) {
	ticker := time.NewTicker(cfg.ProbeInterval)
	defer ticker.Stop()

	probeConf := PingConf{
		PK:         cfg.TargetPK,
		Tries:      1,
		PcktSize:   1, // 1 KB probe — small enough to not contribute meaningfully to load
		LocalRoute: cfg.LocalRoute,
		// The probe must use the measured route's index, or it finds no ping connection.
		RouteIndex: routeIndex,
	}
	var sequence int64

	// probe runs one RTT probe and returns false when the measurement window has closed.
	probe := func() bool {
		// Re-check ctx, or a late probe finds the conn torn down and reports noise.
		if ctx.Err() != nil {
			return false
		}
		// Bound the probe, or its read blocks pumpWg.Wait() past the run end.
		probeConf.Timeout = muxBwProbeTimeout
		if dl, ok := ctx.Deadline(); ok {
			if rem := time.Until(dl); rem < probeConf.Timeout {
				probeConf.Timeout = rem
			}
		}
		if probeConf.Timeout <= 0 {
			return false
		}
		sequence++
		latency, err := s.visor.PingOnce(probeConf)
		elapsed := time.Since(pumpStart)
		ev := &MuxRttProbe{
			Sequence:  sequence,
			ElapsedNs: elapsed.Nanoseconds(),
		}
		if err != nil {
			ev.Error = err.Error()
		} else {
			ev.LatencyNs = latency.Nanoseconds()
			probesMu.Lock()
			*probesOut = append(*probesOut, ev.LatencyNs)
			probesMu.Unlock()
		}
		emit(&MuxBandwidthEvent_RttProbe{RttProbe: ev})
		return true
	}

	// Probe at once, or a window shorter than one interval gets no probes.
	if !probe() {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !probe() {
				return
			}
		}
	}
}

// muxBwSender drains the event channel to stream.Send, one goroutine per RPC.
func muxBwSender(
	stream PingService_StreamMuxBandwidthServer,
	eventCh <-chan *MuxBandwidthEvent,
	errCh chan<- error,
) {
	for ev := range eventCh {
		if err := stream.Send(ev); err != nil {
			errCh <- err
			for range eventCh {
				// Drain remaining events so the producer's send
				// doesn't block. Handler is tearing down.
			}
			return
		}
	}
	errCh <- nil
}

// sendMuxBwError emits one Error event and returns nil, so the event is the error report.
//
//nolint:unparam // error is the handler-signature contract
func (s *PingServer) sendMuxBwError(
	stream PingService_StreamMuxBandwidthServer,
	code, msg string,
) error {
	_ = stream.Send(&MuxBandwidthEvent{ //nolint:errcheck
		TimestampNs: time.Now().UnixNano(),
		Payload: &MuxBandwidthEvent_Error{
			Error: &MuxBandwidthError{Code: code, Message: msg},
		},
	})
	return nil
}

// int64ToFloat converts ns samples to float64 for aggregatePingSamples.
func int64ToFloat(in []int64) []float64 {
	out := make([]float64, len(in))
	for i, v := range in {
		out[i] = float64(v)
	}
	return out
}

// Keeps the math and sort imports in use.
var _ = math.Sqrt
var _ = sort.Float64s
