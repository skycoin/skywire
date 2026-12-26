// Package routersettings pkg/router/routersettings/catalog.go c2-net-routing
//
// The knob catalog. Defaults match pkg/router constants
// (TestCatalogDefaultsMatchConstants). Names are lowercase dotted.
package routersettings

import "time"

// Knob handles. A use site reads its own handle, which costs one atomic load.
//
//nolint:gochecknoglobals // the catalog IS package state, by design
var (
	// Latency band: demote past BandDemoteRatio of median, re-admit inside BandAdmitRatio for
	// hysteresis. The *Tight pair is for capacity mode.
	BandDemoteRatio      = RegisterRatio("band.demote_ratio", 3.0, 1.0, "how far off the active-set median latency an active leg may sit before it is demoted to warm standby")
	BandAdmitRatio       = RegisterRatio("band.admit_ratio", 2.5, 1.0, "how close to the median a warm-standby leg must measure before it is re-admitted (the hysteresis half of band.demote_ratio)")
	BandDemoteRatioTight = RegisterRatio("band.demote_ratio_tight", 2.0, 1.0, "band.demote_ratio while the mux is in capacity (aggregation) mode")
	BandAdmitRatioTight  = RegisterRatio("band.admit_ratio_tight", 1.6, 1.0, "band.admit_ratio while the mux is in capacity (aggregation) mode")
	BandGoodputGateFrac  = RegisterRatioRange("band.goodput_gate_frac", 0.15, 0, 1, "fraction of the best active leg's goodput that spares a leg from latency demotion (high latency it earned by queuing is not a bad route)")
	BandMinLegs          = RegisterMin("band.min_legs", KindCount, 3, 2, "legs carrying a measured latency before band admission runs at all")

	// Per-leg liveness and failover (route_group.go).
	LegLivenessInterval       = RegisterMin("leg.liveness_interval", KindDuration, int64(30*time.Second), int64(time.Second), "how often each multiplexed leg is probed end-to-end with a Ping the destination echoes")
	LegPongMissThreshold      = RegisterMin("leg.pong_miss_threshold", KindCount, 3, 1, "consecutive liveness probes with no echo after which a leg is treated as black-holing and dropped")
	LegDataProgressInterval   = RegisterMin("leg.data_progress_interval", KindDuration, int64(5*time.Second), int64(250*time.Millisecond), "how often the fast data-progress prune samples each leg's delivered bytes")
	LegDataStallGapAge        = RegisterMin("leg.data_stall_gap_age", KindDuration, int64(3*time.Second), int64(100*time.Millisecond), "how long a reorder frontier gap must stay open before the data-progress prune's STALLED path acts")
	LegBlackHoleMinTopBytes   = RegisterMin("leg.blackhole_min_top_bytes", KindBytes, 128*1024, 1024, "bytes the leading leg must have moved over one data-progress interval before a near-silent sibling may be judged a black hole")
	LegSoleBlackHoleSentFloor = RegisterMin("leg.sole_blackhole_sent_floor", KindBytes, 256, 1, "bytes a sole leg must have SENT before its zero delivery counts as a dead route")
	LegSoleBlackHoleTicks     = RegisterMin("leg.sole_blackhole_ticks", KindCount, 3, 1, "consecutive data-progress intervals a sole leg must deliver nothing before a replacement is dialed")
	LegStateResyncInterval    = RegisterMin("leg.state_resync_interval", KindDuration, int64(7*time.Second), int64(time.Second), "how often the active-set side re-asserts its COMPLETE standby/active set to the peer (CapLegState)")
	LegParkMinHold            = RegisterMin("leg.park_min_hold", KindDuration, int64(30*time.Second), int64(time.Second), "how long an adaptive park holds before a leg may be re-admitted")
	LegRehomeAckTimeout       = RegisterMin("leg.rehome_ack_timeout", KindDuration, int64(5*time.Second), int64(100*time.Millisecond), "how long a leg re-home waits for the exit's ack before both groups are left intact")
	LegSplitOnRelease         = RegisterBool("leg.split_on_release", true, "hand a released pool leg back to the pool as its own standby route group (leg split) instead of closing its transport")
	LegHopsMatch              = RegisterBool("leg.hops_match", true, "an automatically added mux leg must have the same forward hop count as the group's first leg, so a packet-level group never stripes a direct transport alongside a multi-hop chain (off: any length)")

	// Suspend service loops on quiet or single-leg groups to save idle CPU (service_gate.go).
	// 0 disables.
	MuxIdleSuspendGrace = RegisterZeroable("mux.idle_suspend_grace", KindDuration, int64(2*time.Second), "how long after the last send before a group's traffic-gated service loops may park; 0 keeps them ticking always")

	// The outclassed-leg gate (route_mux.go ruleProbeOnlyLegsLocked).
	LegStarveRatio     = RegisterRatio("leg.starve_ratio", 6.0, 1.0, "how many times the best active leg's delay basis a leg's own may exceed before it is cut to a probe per window")
	LegProbeBytes      = RegisterMin("leg.probe_bytes", KindBytes, 64*1024, 1024, "what a leg cut to probe-only may carry per window")
	LegProbeMinBasisMs = RegisterRatio("leg.probe_min_basis_ms", 250.0, 1.0, "absolute delay basis in ms under which no leg is ever cut to a probe, so two fast legs with a large ratio are left alone")
	LegProbeMinWindow  = RegisterMin("leg.probe_min_window", KindDuration, int64(250*time.Millisecond), int64(10*time.Millisecond), "floor on the probe window for a leg whose delay basis is short")
	LegDelivAlpha      = RegisterRatioRange("leg.deliv_alpha", 0.3, 0, 1, "weight of the newest sample in the per-leg SACK-proven delivery EWMA the goodput half of the gate reads")

	// RACK-TLP retransmit threshold (route_mux.go, rack_tlp.go, sack.go).
	RackReorderFactor       = RegisterRatio("rack.reorder_factor", 1.25, 1.0, "slowest active leg's RTT times this is the reordering tolerance before a sequence is presumed lost")
	RackFloor               = RegisterMin("rack.floor", KindDuration, int64(60*time.Millisecond), int64(time.Millisecond), "never retransmit sooner than this (anti-storm)")
	RackCeil                = RegisterMin("rack.ceil", KindDuration, int64(1500*time.Millisecond), int64(10*time.Millisecond), "never wait longer than this before presuming loss")
	RackDefaultNoRTT        = RegisterMin("rack.default_no_rtt", KindDuration, int64(300*time.Millisecond), int64(time.Millisecond), "retransmit threshold before any leg RTT has been measured")
	RackFactorMax           = RegisterRatio("rack.factor_max", 3.0, 1.0, "ceiling on the DSACK-driven widening of rack.reorder_factor")
	RackDSACKGrowStep       = RegisterMin("rack.dsack_grow_step", KindCount, 250, 1, "thousandths the reorder factor widens by per DSACK (a spurious retransmit observed)")
	RackDecayStep           = RegisterMin("rack.decay_step", KindCount, 25, 1, "thousandths the reorder factor narrows by per clean SACK, back toward the baseline")
	RackRetxMinAge          = RegisterMin("rack.retx_min_age", KindDuration, int64(750*time.Millisecond), int64(10*time.Millisecond), "fallback minimum age of an unacked sequence before retransmit when no RACK threshold applies")
	RackRetxBackoffMaxShift = RegisterMin("rack.retx_backoff_max_shift", KindCount, 3, 1, "how many doublings the per-sequence retransmit backoff may take")

	// The receiver's reorder buffer (route_mux.go, reorder.go, route_group.go).
	ReorderWindow        = RegisterMin("reorder.window", KindCount, 32768, 256, "how many out-of-order packets the receiver holds before the last-resort drop; also the sender's retransmit buffer depth")
	ReorderTimeout       = RegisterMin("reorder.timeout", KindDuration, int64(1500*time.Millisecond), int64(50*time.Millisecond), "how long a frontier gap may stay open before it counts as a stall (it is never skipped)")
	ReorderStallInterval = RegisterMin("reorder.stall_interval", KindDuration, int64(500*time.Millisecond), int64(20*time.Millisecond), "how often the receive side checks for a stuck frontier gap and SACKs it")

	// Per-leg send window: SACK-proven delivery per RTT times the margin, clamped between floor
	// and ceiling.
	EcfMaxWindowBytes = RegisterMin("ecf.max_window_bytes", KindBytes, 8*1024*1024, 4096, "per-leg send window ceiling")
	EcfMinWindowBytes = RegisterMin("ecf.min_window_bytes", KindBytes, 128*1024, 1024, "per-leg send window floor")
	EcfWindowMargin   = RegisterRatio("ecf.window_margin", 2.0, 0, "multiplier on proven delivery-per-RTT that sets a leg's send window")
	SendWindowWaitMax = RegisterMin("send.window_wait_max", KindDuration, int64(250*time.Millisecond), int64(time.Millisecond), "how long a writer parks when every ready leg is at its window before sending anyway")
	SendWindowPoll    = RegisterMin("send.window_poll", KindDuration, int64(20*time.Millisecond), int64(time.Millisecond), "how often a parked writer re-checks, in case a wake-up was coalesced")
	// SendWindowRefreshInterval drives a live ticker, and the 10 ms floor stops a mistyped value
	// spinning the loop.
	SendWindowRefreshInterval = RegisterMin("send.window_refresh_interval", KindDuration, int64(100*time.Millisecond), int64(10*time.Millisecond), "how often each leg's send window is recomputed; a window can double per refresh, so this paces the ramp")

	// SACK feedback cadence (route_mux.go, route_group.go).
	SackMinInterval     = RegisterMin("sack.min_interval", KindDuration, int64(25*time.Millisecond), int64(time.Millisecond), "minimum spacing between receiver-side SACKs")
	SackDelayedAckDelay = RegisterMin("sack.delayed_ack_delay", KindDuration, int64(100*time.Millisecond), int64(time.Millisecond), "how long after clean in-order delivery the one-shot delayed ack fires")
	SackLegSilence      = RegisterMin("sack.leg_silence", KindDuration, int64(500*time.Millisecond), int64(50*time.Millisecond), "SACKs ride the primary leg unless it has received nothing for this long while another leg has; they then ride the leg that received last, so a leg dead in both directions cannot swallow every SACK")

	// Tail-loss probe (rack_tlp.go).
	TLPPTOFactor     = RegisterRatio("tlp.pto_factor", 2.0, 1.0, "probe timeout is this times the slowest active leg's RTT (RFC 8985)")
	TLPMinPTO        = RegisterMin("tlp.min_pto", KindDuration, int64(100*time.Millisecond), int64(time.Millisecond), "never probe sooner than this (anti-spurious)")
	TLPMaxPTO        = RegisterMin("tlp.max_pto", KindDuration, int64(2*time.Second), int64(10*time.Millisecond), "never wait longer than this before probing the tail")
	TLPMaxProbes     = RegisterMin("tlp.max_probes", KindCount, 2, 1, "consecutive tail probes per stall before deferring to the other recovery paths")
	TLPCheckInterval = RegisterMin("tlp.check_interval", KindDuration, int64(100*time.Millisecond), int64(10*time.Millisecond), "tail-loss-probe service-loop cadence")

	// Proactive head-of-line retransmit (hol_retx.go).
	HolRetxGapFloor    = RegisterMin("hol.gap_floor", KindDuration, int64(4*time.Millisecond), int64(time.Millisecond), "low floor on the frontier-gap age that triggers a proactive HoL retransmit")
	HolRetxRTTFactor   = RegisterRatio("hol.rtt_factor", 1.0, 0, "fastest live leg's RTT times this is the gap-age threshold for a proactive HoL retransmit")
	HolRetxMaxFill     = RegisterMin("hol.max_fill", KindCount, 4, 1, "how many contiguous missing sequences one proactive nudge retransmits")
	HolRetxPerSeqFloor = RegisterMin("hol.per_seq_floor", KindDuration, int64(4*time.Millisecond), int64(time.Millisecond), "low floor on the per-sequence re-nudge interval, so a stuck frontier is not resent in a storm")

	// Shared-bottleneck detection (bottleneck.go). sbd.enabled is the explicit
	// off switch the rig used to fake with a huge sbd.min_samples.
	SBDEnabled         = RegisterBool("sbd.enabled", true, "run shared-bottleneck detection at all; off stops both the sampling and the rulings")
	SBDMinSamples      = RegisterMin("sbd.min_samples", KindCount, 4, 1, "per-leg delay samples a shared-bottleneck verdict needs before it may group a leg")
	SBDSampleInterval  = Register("sbd.sample_interval", KindDuration, int64(50*time.Millisecond), "minimum spacing between two per-SACK delay samples folded into one leg's window")
	SBDWindowSamples   = RegisterMin("sbd.window_samples", KindCount, 8, 2, "moving-window depth per leg over which the delay summary statistics are computed")
	SBDSkewTol         = RegisterRatio("sbd.skew_tol", 0.5, 0, "maximum |skew_i - skew_j| for two legs to be judged co-bottlenecked")
	SBDCVTolFrac       = RegisterRatio("sbd.cv_tol_frac", 0.5, 0, "maximum relative difference in coefficient of variation for two legs to be judged co-bottlenecked")
	SBDFreqTol         = RegisterRatio("sbd.freq_tol", 0.4, 0, "maximum |freq_i - freq_j| (mean-crossing rate) for two legs to be judged co-bottlenecked")
	SBDTrialWindow     = Register("sbd.trial_window", KindDuration, int64(3*time.Second), "how long a shared-bottleneck park is held as a trial before the aggregate goodput is re-read")
	SBDTrialLoss       = RegisterRatioRange("sbd.trial_loss", 0.15, 0, 1, "fraction of aggregate goodput a park may cost before it is undone")
	SBDBackoff         = Register("sbd.backoff", KindDuration, int64(5*time.Minute), "how long a pair whose park trial failed is exempt from shared-bottleneck merging (doubles per repeat)")
	SBDMinEvidenceRate = RegisterMin("sbd.min_evidence_rate", KindBytes, 64*1024, 1024, "aggregate goodput a group must carry before a shared-bottleneck ruling may park a leg")
	SBDDemote          = RegisterBool("sbd.demote", false, "let a shared-bottleneck ruling PARK a leg; off means rulings are recorded as sbd_ruling mux events only")

	// FEC block geometry (fec_mux.go). K data frames plus R repair frames per
	// block recovers all K from any K of the K+R.
	FECEnabled = RegisterBool("fec.enabled", false, "advertise FEC on NEW mux route groups")
	FECK       = RegisterMin("fec.k", KindCount, 8, 1, "data frames per FEC block")
	FECR       = RegisterMin("fec.r", KindCount, 2, 1, "repair frames per FEC block")

	// ECF selector internals (transport_selector.go).
	EcfBeta               = RegisterRatio("ecf.beta", 0.25, 0, "hysteresis: a latched wait inflates the slow leg's delivery estimate by 1+this on the next pick")
	EcfDefaultFrameBytes  = RegisterMin("ecf.default_frame_bytes", KindBytes, 1024, 1, "in-flight increment charged for a frame whose size the caller did not supply")
	EcfRttAlpha           = RegisterRatio("ecf.rtt_alpha", 0.3, 0, "weight of the newest sample in the per-leg mean-RTT EWMA")
	EcfJitterAlpha        = RegisterRatio("ecf.jitter_alpha", 0.3, 0, "weight of the newest sample in the per-leg jitter (sigma) EWMA")
	EcfColdBootstrapBytes = RegisterMin("ecf.cold_bootstrap_bytes", KindBytes, 64*1024, 1024, "how much a leg of unknown capacity may carry before a spill is forced, so cold start fans out instead of hammering one leg")
	EcfCongestRttFactor   = RegisterRatio("ecf.congest_rtt_factor", 4.0, 1.0, "a leg counts as saturated once its mean RTT passes this multiple of its own baseline")
	EcfRttMinCreep        = RegisterRatioRange("ecf.rtt_min_creep", 0.02, 0, 1, "per-refresh fraction of the mean-baseline RTT gap by which a leg's baseline creeps upward")

	// The unidirectional flip controller (unidir.go).
	UnidirFlipInterval      = RegisterMin("unidir.flip_interval", KindDuration, int64(time.Second), int64(100*time.Millisecond), "flip-controller tick cadence")
	UnidirFlipRatio         = RegisterRatio("unidir.flip_ratio", 2.0, 1.0, "flip the direction-to-leg-class mapping when the heavy direction is at least this times the light one")
	UnidirFlipHysteresis    = RegisterMin("unidir.flip_hysteresis", KindCount, 3, 1, "consecutive qualifying ticks before flipping")
	UnidirFlipCooldownTicks = RegisterMin("unidir.flip_cooldown_ticks", KindCount, 3, 1, "ticks to hold after a flip before another")
	UnidirFlipMinGoodput    = RegisterMin("unidir.flip_min_goodput", KindBytes, 8192, 1, "bytes/sec floor under which the flip controller ignores the asymmetry as idle noise")

	// Forward fan-out under load (unidir.go): engage after the confined leg stays full and a
	// sibling is close in latency, release when load ends.
	UnidirFanoutEngage  = RegisterMin("unidir.fanout_engage", KindDuration, int64(300*time.Millisecond), int64(50*time.Millisecond), "how long a FORWARD upload must keep filling its confined leg's send window before the upload fans out over its sibling legs")
	UnidirFanoutRelease = RegisterMin("unidir.fanout_release", KindDuration, int64(2*time.Second), int64(100*time.Millisecond), "how long without a full FORWARD send window before the fan-out is released and the upload returns to its single leg")
	UnidirFanoutMaxSkew = RegisterRatio("unidir.fanout_max_skew", 2.0, 1.0, "the most a sibling leg's latency may exceed the confined FORWARD leg's before it is too skewed to carry upload overflow")

	// A directional group's sole leg is judged by the group's aggregate receive
	// (soleLegBlackHoleExempt).
	UnidirSoleBlackHoleExemptRecvFloor = RegisterMin("unidir.sole_blackhole_exempt_recv_floor", KindBytes, 16*1024, 1, "per-tick GROUP recv above which a directional group's sole active leg is exempt from the sole-leg black-hole reaping")

	// Standby pool arbiter (pool_arbiter.go): bounds how fast pooled tunnels are spent as legs
	// and how long held.
	PoolLegInterval = RegisterMin("pool.leg_interval", KindDuration, int64(5*time.Second), int64(time.Second), "the least time between two legs one active tunnel takes from the standby pool")
	PoolLegRelease  = RegisterMin("pool.leg_release", KindDuration, int64(30*time.Second), int64(time.Second), "how long an active tunnel must show no load before a leg it took from the standby pool is released")
	PoolMinStandby  = RegisterMin("pool.min_standby", KindCount, 2, 0, "how many tunnels the standby pool must keep; the arbiter never takes a leg that would leave fewer")
	// PoolActiveWidth is the least legs an active tunnel of a role-reporting app targets under
	// load. mux.app_width overrides.
	PoolActiveWidth = RegisterMin("pool.active_width", KindCount, 2, 1, "legs an active tunnel of a role-reporting app targets under load, taking the extra ones from the standby pool; mux.app_width for the app overrides it")
	// MuxShape is the session target, k tunnels of n legs ("4x1", "1x4"). "auto" is one tunnel
	// each at pool.active_width (mux_shape_converge.go).
	MuxShape = RegisterString("mux.shape", ShapeAuto,
		"target multiplexing SHAPE of a session (one app, one exit): auto = as many tunnels as the app holds, each at pool.active_width legs; <k>x<n> = k tunnels of n legs (2x2, 4x1, 1x4); a comma list gives each tunnel its own leg count (2,1,1). An explicit shape is converged toward one move per tick; visor state reports it as shape_target",
		ValidateShape)
	// MuxShapeHold stops the converger without changing the target, set for frozen apps
	// (docs/design/mux-shape-axis.md I8).
	MuxShapeHold = RegisterBool("mux.shape_hold", false,
		"hold the shape converger still: no compose, decompose, promote or park toward mux.shape while set; the visor sets it for an app whose pool.freeze or tunnel.freeze_active is on")
	// ShapeRetryBackoff leaves a chain alone after an unacked re-home or split, doubling to 20x,
	// since retrying stalls striping.
	ShapeRetryBackoff = RegisterMin("shape.retry_backoff", KindDuration, int64(30*time.Second), int64(time.Second),
		"how long the shape converger leaves a chain alone after a re-home or split of it went unacknowledged; doubles per failure up to 20x this")
	// PoolComposeIdle keeps active tunnels composed even when idle, so a leg cut has a spare
	// already in place.
	PoolComposeIdle = RegisterBool("pool.compose_idle", true, "keep an active tunnel of a role-reporting app at pool.active_width legs even when idle, so a leg cut fails over instantly; false = take extra legs only under load")
	// PoolLoadMinBps is the arbiter's load floor, so keepalives and control frames do not count
	// as load.
	PoolLoadMinBps = RegisterMin("pool.load_min_bps", KindCount, 262144, 0, "the least sustained wire rate, in bytes per second, that counts as load for the standby-pool arbiter")
	// PoolAllowDuplicateRoute offers a pooled tunnel as a leg even if the same app already holds
	// its whole path.
	PoolAllowDuplicateRoute = RegisterBool("pool.allow_duplicate_route", false, "offer a pooled tunnel as a leg plan even when a sibling tunnel already holds the same hop path")

	// Filters on standby routes before they become aux-leg plans (pool_legs.go). Defaults admit
	// everything.
	PoolPlanSeedCap = RegisterMin("pool.plan_seed_cap", KindCount, 16, 1, "how many standby siblings' routes are offered to the warm-route pool in one seed")
	PoolMaxHops     = RegisterZeroable("pool.max_hops", KindCount, 0, "ceiling on a pool leg plan's hop count; a longer route is skipped (0 = any)")
	PoolTpTypes     = RegisterList("pool.tp_types", "transport types a pool leg plan's FIRST HOP must have, e.g. stcpr,sudph (comma-separated; empty = any type)")
	PoolExcludePKs  = RegisterList("pool.exclude_pks", "public keys a pool leg plan must not touch, as a first hop or an intermediate (comma-separated FULL keys; empty = no exclusion)")
	// A settled pool makes no dials, and its route count came from the last
	// dial's query, so transports gained since then were never counted.
	PoolBoundRefresh = RegisterZeroable("pool.bound_refresh", KindDuration, int64(2*time.Minute), "how often the disjoint routes to a pooled exit are re-counted, so a settled standby pool grows onto transports gained since; 0 = only when a dial asks")

	// FORWARD-direction confinement (route_mux.go selectConfinedForward).
	ForwardSpill         = RegisterBool("forward.spill", false, "let a FORWARD frame leave its confined leg when that leg is at its send window; off means the writer waits")
	ForwardSwitchMargin  = RegisterRatioRange("forward.switch_margin", 0.2, 0, 1, "how much lower a challenger leg must measure before the forward direction moves to it")
	ForwardSwitchSamples = RegisterMin("forward.switch_samples", KindCount, 2, 1, "consecutive refreshes a challenger must clear forward.switch_margin for")

	// Transit write path (router_forward.go): per-transport queue and writer, each write bounded
	// by forward.write_timeout.
	ForwardWriteTimeout    = RegisterMin("forward.write_timeout", KindDuration, int64(2*time.Second), int64(50*time.Millisecond), "how long ONE transit (forward/intermediary) write may take before the frame is dropped; it is also the deadline charged to the underlying conn, so it caps how long a wedged peer can hold the transport write lock")
	ForwardQueueDepth      = RegisterMin("forward.queue_depth", KindCount, 1024, 1, "frames the per-next-hop transit queue holds before a further frame is dropped as forward_drop_queue_full (read when a transport first forwards; a change applies to queues created after it)")
	ForwardQueueBytes      = RegisterZeroable("forward.queue_bytes", KindBytes, 0, "second bound on the same queue, in BYTES rather than frames; 0 is off, which is the shipped behavior. forward.queue_depth alone is a frame count, so a peer that stops draining a bulk transfer can hold depth × max frame size — set this to cap what one wedged transit peer may cost a visor's heap")
	ForwardWriterIdle      = RegisterMin("forward.writer_idle", KindDuration, int64(2*time.Minute), int64(time.Second), "how long a next hop's writer goroutine waits with an empty queue before retiring, so a visor that transits for many short-lived peers does not keep one goroutine per peer for its whole uptime")
	ForwardDropEventWindow = RegisterMin("forward.drop_event_window", KindDuration, int64(time.Minute), int64(time.Second), "how often ONE transport may record a forward_drops mux event, so a peer that black-holes a bulk transfer costs one line per window, not one per frame")

	// Route exclusion after an early death (dead_route_cache.go).
	DeadRouteHold    = RegisterMin("route.dead_hold", KindDuration, int64(60*time.Second), int64(time.Second), "how long a route that died young is kept out of the next diversify search")
	DeadRouteHoldMax = RegisterMin("route.dead_hold_max", KindDuration, int64(8*time.Minute), int64(time.Second), "ceiling on the doubling applied to that window on each repeat death")

	// Dial-time route ranking and candidate knobs, shown by `route settings dial`.
	DialUnknownLatencyCostMs = RegisterScale("dial.unknown_latency_cost_ms", 1000.0, "what a hop with NO latency measurement costs a candidate's score, in ms; 0 drops the penalty")
	DialUnknownHopPenaltyMs  = RegisterScale("dial.unknown_hop_penalty_ms", 150.0, "what ONE unmeasured hop costs a partially measured path, in ms; 0 drops the penalty")
	DialTypePriorScale       = RegisterScale("dial.type_prior_scale", 1.0, "multiplier on the transport-TYPE ranking prior (the class penalty a hop carries until its link has a throughput measurement); 0 ranks on RTT alone")
	DialThroughputPriorScale = RegisterScale("dial.throughput_prior_scale", 1.0, "multiplier on the MEASURED-throughput ranking band; 0 ranks on RTT alone")
	DialCandidates           = RegisterMin("dial.candidates", KindCount, 3, 1, "floor on how many routes a mux dial asks the route finder for")
	DialCandidateHeadroom    = RegisterZeroable("dial.candidate_headroom", KindCount, 2, "extra routes requested on top of the mux degree so the disjoint pick can still reach its target; 0 asks for exactly the degree")
	DialDiversifyCandidates  = RegisterMin("dial.diversify_candidates", KindCount, 128, 1, "routes a DIVERSIFY dial (a standby-pool fill) asks the route finder for: the pool needs a candidate the tunnels it already holds do not use, and the rank-ordered top few are exactly the ones they do — a window narrower than the pool is deep is what used to leave free first hops unseen just outside it")
	DialForegroundMux        = RegisterMin("dial.foreground_mux", KindCount, 16, 1, "how many mux legs are established SYNCHRONOUSLY at dial time before the background self-heal fills the rest")
	DialTunnelLegs           = RegisterSigned("dial.tunnel_legs", KindCount, 0, -1, "legs an app tunnel is dialed with: 0 = exactly what the app asked for, -1 = the visor's mux width, n = n legs (per-app scopeable)")
	DialLocalGraph           = RegisterBool("dial.local_graph", false, "hold transport discovery's whole graph to calculate routes locally and rank route-finder answers; off routes through the RSN oracle, neighbors' transport lists and the route finder, and ranks with this visor's own transports only")
	MuxAppWidth              = RegisterList("mux.app_width", "per-app mux width, as comma-separated app=n entries (e.g. skysocks-client=2); when dial.tunnel_legs resolves to -1 for an app with an entry here, its width is used instead of the visor's adaptive mux width, and it also caps how wide that app's ACTIVE tunnels may self-heal/widen")
	DeadRouteYoungAge        = RegisterMin("route.dead_young_age", KindDuration, int64(12*time.Second), int64(time.Second), "how soon after dial a route's death counts as evidence the route is dead rather than a normal teardown")
	WarmPlanTTL              = RegisterMin("warm.plan_ttl", KindDuration, int64(30*time.Second), int64(time.Second), "staleness bound on a cached disjoint route plan in the warm pool")
	WarmPlanBucketCap        = RegisterMin("warm.plan_bucket_cap", KindCount, 64, 1, "how many distinct disjoint plans the warm pool holds per exit")

	// Batched route setup to one exit, used only if the node advertised CapBatchRouteSetup.
	// These knobs shape it, not gate it.
	SetupBatchWindow       = RegisterMin("setup.batch_window", KindDuration, int64(40*time.Millisecond), int64(time.Millisecond), "how long a route setup waits to collect sibling dials to the same exit before sending them as one batched request")
	SetupBatchMax          = RegisterMin("setup.batch_max", KindCount, 16, 1, "most routes carried in one batched setup request; 1 disables batching and sends singles")
	SetupFillInflight      = RegisterMin("setup.fill_inflight", KindCount, 8, 1, "how many standby-pool tunnel dials run concurrently, which is also how many routes a fill can offer one batch")
	SetupPlanClaimTTL      = RegisterMin("setup.plan_claim_ttl", KindDuration, int64(20*time.Second), int64(time.Second), "how long a concurrent dial holds its claim on an oracle candidate path, so N dials in one fill take N DISTINCT intermediates")
	SetupFirstHopFilterMax = RegisterMin("setup.first_hop_filter_max", KindCount, 8, 1, "held first hops beyond which first-hop diversity may stop being a filter and become a ranking term, so a deep pool can still grow over a reused first hop with a distinct intermediate; ONLY consulted when pool.allow_duplicate_route is on — by default a pool with no free first hop settles instead of sharing one")

	// Per-destination setup circuit breaker (setupmetrics/stats.go), off by default since the
	// setup node cannot see the source's live groups.
	SetupCircuitBreaker         = RegisterBool("setup.circuit_breaker", false, "open a per-destination lockout at the route setup node after setup.circuit_fail_threshold consecutive failures; OFF by default because the node cannot see the source visor's live route groups to that destination, so one misattributed burst locks out a reachable exit. Failures are classified and counted either way")
	SetupCircuitFailThreshold   = RegisterMin("setup.circuit_fail_threshold", KindCount, 3, 1, "consecutive setup failures attributed to one destination, inside setup.circuit_fail_window, that trip its breaker OPEN")
	SetupCircuitOpenDuration    = RegisterMin("setup.circuit_open_duration", KindDuration, int64(5*time.Minute), int64(time.Second), "how long a tripped breaker refuses every setup to that destination before it admits one half-open probe")
	SetupCircuitMaxOpenDuration = RegisterMin("setup.circuit_max_open_duration", KindDuration, int64(30*time.Minute), int64(time.Second), "total time in the open/half-open cycle after which a breaker is force-closed, so a destination that is actually alive cannot be locked out forever")
	SetupCircuitFailWindow      = RegisterMin("setup.circuit_fail_window", KindDuration, int64(5*time.Minute), int64(time.Second), "how close together those failures must fall to count as consecutive; a slower trickle resets the counter instead of tripping the breaker")

	// Mux event history (mux_events.go). Per-group rings stop a chatty group evicting others.
	MuxEventRingSize     = RegisterMin("mux.event_ring_size", KindCount, 256, 8, "how many mux events the router's shared ring keeps")
	MuxEventRingPerGroup = RegisterMin("mux.event_ring_per_group", KindCount, 64, 8, "how many of its own events each route group keeps, so a chatty group cannot evict another's history")
	MuxEventsPerGroup    = RegisterMin("mux.events_per_group", KindCount, 8, 1, "how many of a group's own events ride along in its mux info snapshot")

	// Capabilities are advertised on new route groups only, so turning one off never breaks a
	// live session.
	MuxPerFrameNoise = RegisterBool("mux.per_frame_noise", true, "advertise CapPerFrameNoise (the inverse multiplexer's per-frame AEAD) on NEW route groups")
	MuxSACK          = RegisterBool("mux.sack", true, "advertise CapSACK (selective-acknowledgement retransmit) on NEW route groups")
	MuxHOLRetx       = RegisterBool("mux.hol_retx", true, "advertise CapHOLRetx (proactive head-of-line retransmit) on NEW route groups")
	MuxDeliveryCRC   = RegisterBool("mux.delivery_crc", true, "stamp each mux data frame with a CRC32C over (sequence ‖ payload), verified at delivery; advertises CapDeliveryCRC on NEW route groups")
)
