// Package skysettings pkg/skysocks/skysettings/skysettings.go c2-app-proxy
//
// Registry of skysocks-client tuning knobs, where unset keeps the compiled default.
// It has no skywire imports so the CLI can read it without linking pkg/skysocks.
package skysettings

import (
	"cmp"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Kind is how a knob's int64 payload is read. Durations are ns, ratios float64 bits,
// bools 0/1 and enums an index into Def.Enum.
type Kind string

// The knob kinds.
const (
	KindBytes    Kind = "bytes"
	KindCount    Kind = "count"
	KindDuration Kind = "duration"
	KindRatio    Kind = "ratio"
	// KindBool is a 0 or 1 flag, printed as false/true. A default-off mechanism is turned on
	// live with it, without a flag gate.
	KindBool Kind = "bool"
	KindEnum Kind = "enum"
	// KindList is a comma-separated token list. It is the one kind whose payload is not an
	// int64, so it travels beside the numeric map (see ApplyText).
	KindList Kind = "list"
)

// Knob names. Lowercase dotted, grouped by the machinery they steer.
const (
	PoolFillInterval    = "pool.fill_interval"
	PoolRetryBackoffMin = "pool.retry_backoff_base"
	PoolRetryBackoffMax = "pool.retry_backoff_max"
	PoolRetryRounds     = "pool.retry_rounds"
	PoolStandbyRTTStale = "pool.standby_rtt_stale"
	PoolSize            = "pool.size"
	PoolSizeCap         = "pool.size_cap"
	PoolFreeze          = "pool.freeze"
	PoolExcludePKs      = "pool.exclude_pks"
	PoolRequireTpTypes  = "pool.require_tp_types"

	TunnelProbeInterval    = "tunnel.probe_interval"
	TunnelLivenessInterval = "tunnel.liveness_interval"
	TunnelProbeFailWindow  = "tunnel.probe_fail_window"
	TunnelRTTAlpha         = "tunnel.rtt_alpha"
	TunnelPromoteInterval  = "tunnel.promote_interval"
	TunnelPromoteMargin    = "tunnel.promote_margin"
	TunnelPromoteHold      = "tunnel.promote_hold"
	TunnelParkMinHold      = "tunnel.park_min_hold"

	TunnelGoodputAlpha         = "tunnel.goodput_alpha"
	TunnelGoodputFresh         = "tunnel.goodput_fresh"
	TunnelGoodputMinWindows    = "tunnel.goodput_min_windows"
	TunnelPromoteGoodputMargin = "tunnel.promote_goodput_margin"
	TunnelPromoteQuietBytes    = "tunnel.promote_quiet_bytes"
	TunnelPromoteIdleBps       = "tunnel.promote_idle_bps"

	TunnelAuditionWindow    = "tunnel.audition_window"
	TunnelAuditionEvery     = "tunnel.audition_every"
	TunnelAuditionParallel  = "tunnel.audition_parallel"
	TunnelPriorRefresh      = "tunnel.prior_refresh"
	TunnelExitOpenPenalty   = "tunnel.exit_open_penalty"
	TunnelMeterSampleMin    = "tunnel.meter_sample_min"
	TunnelMeterCapDecay     = "tunnel.meter_cap_decay"
	TunnelMeterFresh        = "tunnel.meter_fresh"
	TunnelSnubAfter         = "tunnel.snub_after"
	TunnelExitOpenTimeout   = "tunnel.exit_open_timeout"
	TunnelExitOpenRTTFactor = "tunnel.exit_open_rtt_factor"
	TunnelFirstByteTimeout  = "tunnel.first_byte_timeout"
	TunnelSnubHold          = "tunnel.snub_hold"
	TunnelDepthMargin       = "tunnel.depth_margin"
	TunnelCount             = "tunnel.count"
	TunnelGroupDialCeiling  = "tunnel.group_dial_ceiling"
	TunnelRTTMinWindow      = "tunnel.rtt_min_window"
	TunnelRTTSamplesCap     = "tunnel.rtt_samples_cap"
	TunnelFreezeActive      = "tunnel.freeze_active"
	TunnelAdoptReserves     = "tunnel.adopt_reserves"
	TunnelAdoptRefusedHold  = "tunnel.adopt_refused_hold"

	MuxCap   = "mux.cap"
	MuxWidth = "mux.width"

	RangePort            = "range.port"
	RangeClassifyTimeout = "range.classify_timeout"

	ChunkMaxBytes          = "chunk.max_bytes"
	ChunkProbeBytes        = "chunk.probe_bytes"
	ChunkMinBytes          = "chunk.min_bytes"
	ChunkPerTunnel         = "chunk.per_tunnel"
	ChunkConcurrency       = "chunk.concurrency"
	ChunkTunnelConcurrency = "chunk.tunnel_concurrency"
	ChunkRetryBudget       = "chunk.retry_budget"
	ChunkIdleTimeout       = "chunk.idle_timeout"
	RelayQuietTimeout      = "relay.quiet_timeout"
	ChunkFreeRetries       = "chunk.free_retries"
	ChunkOutstandingFactor = "chunk.outstanding_factor"
	ChunkDepthDynamic      = "chunk.depth_dynamic"
	ChunkDepthMin          = "chunk.depth_min"
	ChunkDepthMax          = "chunk.depth_max"

	UploadStripeMinBytes = "upload.stripe_min_bytes"
	UploadChunkBytes     = "upload.chunk_bytes"
	UploadMemBytes       = "upload.mem_bytes"
	UploadConcurrency    = "upload.concurrency"
	UploadReplayMaxBytes = "upload.replay_max_bytes"
	UploadProbeTTL       = "upload.probe_ttl"
	UploadAckTimeout     = "upload.ack_timeout"
	UploadIdleTimeout    = "upload.idle_timeout"
	UploadDurableWait    = "upload.durable_wait"
	UploadResendPasses   = "upload.resend_passes" //nolint:gosec // G101: "passes" here is a retry count, not a password
	UploadEarlyTries     = "upload.early_tries"
	UploadEarlyWaitMax   = "upload.early_wait_max"
	UploadBusyBackoff    = "upload.busy_backoff"
	UploadBusyTries      = "upload.busy_tries"
	UploadCutTries       = "upload.cut_tries"
	UploadReplayTries    = "upload.replay_tries"
	UploadDepthDynamic   = "upload.depth_dynamic"
	UploadBurstPlan      = "upload.burst_plan"

	SpreadMaxShare  = "spread.max_share"
	SpreadMinRoutes = "spread.min_routes"
	SpreadEndgame   = "spread.endgame"
	SpreadWeight    = "spread.weight"
)

// The values SpreadWeight takes. rate assigns in proportion to capacity (performance) and
// even assigns equally (privacy).
const (
	SpreadWeightRate = "rate"
	SpreadWeightEven = "even"
)

// Def is a knob's static description: everything the CLI needs to parse a
// value for it and to print it back.
type Def struct {
	Name    string `json:"name"`
	Kind    Kind   `json:"kind"`
	Default int64  `json:"-"`
	Doc     string `json:"doc,omitempty"`
	// Enum lists the accepted values of a KindEnum knob, in payload order:
	// the knob's int64 IS the index into this slice.
	Enum []string `json:"enum,omitempty"`
}

type knob struct {
	def Def
	cur atomic.Int64
	set atomic.Bool
	// list holds the tokens of a KindList knob. nil and empty both mean the default, no
	// entries, so a filter filters nothing.
	list atomic.Pointer[[]string]
	// zeroOK marks a count where 0 means off (spread.min_routes). Other counts refuse 0 or
	// less, which would stall a gate.
	zeroOK bool
}

var (
	mu      sync.RWMutex
	knobs   = map[string]*knob{}
	order   []string
	version atomic.Uint64
)

func register(name string, kind Kind, def int64, doc string) {
	k := &knob{def: Def{Name: name, Kind: kind, Default: def, Doc: doc}}
	k.cur.Store(def)
	knobs[name] = k
	order = append(order, name)
}

// registerZeroable is register for a count where 0 means off. Other counts refuse 0 or
// less, which would stall a gate.
func registerZeroable(name string, def int64, doc string) {
	register(name, KindCount, def, doc)
	knobs[name].zeroOK = true
}

// registerList registers a KindList knob. Its default is always the empty list, a filter
// that admits everything.
func registerList(name string, doc string) {
	register(name, KindList, 0, doc)
}

// registerEnum registers a KindEnum knob: values in payload order, the default
// given as an index into them.
func registerEnum(name string, values []string, def int64, doc string) {
	register(name, KindEnum, def, doc)
	knobs[name].def.Enum = values
}

func ratio(f float64) int64 { return int64(math.Float64bits(f)) } //nolint:gosec

func boolVal(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func init() {
	register(PoolFillInterval, KindDuration, int64(2*time.Second),
		"how often the keepalive loop adds one more standby tunnel")
	register(PoolRetryBackoffMin, KindDuration, int64(30*time.Second),
		"first wait after a round of failed standby-pool dials")
	register(PoolRetryBackoffMax, KindDuration, int64(4*time.Minute),
		"ceiling on the standby-pool dial backoff")
	register(PoolRetryRounds, KindCount, 3,
		"rounds of failed dials before the pool fill rests until a death")
	register(PoolStandbyRTTStale, KindDuration, int64(15*time.Second),
		"how long a standby tunnel may be silent and still be promoted")
	// Live twin of --standby-pool. Unset, the flag wins and its default -1 auto-sizes up to
	// pool.size_cap. The 32 is only what an unset read would return.
	registerZeroable(PoolSize, 32,
		"CEILING on tunnels held to the exit including the active ones; overrides --standby-pool once set (0 = active tunnels only)")
	// Bound on an auto-sized pool. Each standby is a route group on the exit too, and 128
	// cost the rig exit about 90 route groups (+75 MiB) and churned uploads.
	register(PoolSizeCap, KindCount, 32,
		"ceiling on an auto-sized pool (--standby-pool -1): it holds one tunnel per disjoint route to the exit, up to this many")
	register(PoolFreeze, KindBool, boolVal(false),
		"hold the active set still: the promoter makes no discretionary swap and the pool neither fills nor shrinks. A dead tunnel is still replaced, and a reconcile the operator asks for still runs")
	registerList(PoolExcludePKs,
		"public keys the pool's dials must not use as a first hop or an intermediate (comma-separated; empty = no exclusion)")
	registerList(PoolRequireTpTypes,
		"transport types a pool dial's FIRST HOP must have, e.g. stcpr,sudph (comma-separated; empty = any type)")

	register(TunnelProbeInterval, KindDuration, int64(5*time.Second),
		"how often each tunnel's RTT is re-measured (also the settings-pull tick)")
	register(TunnelLivenessInterval, KindDuration, int64(15*time.Second),
		"how often the keepalive loop probes each tunnel for liveness")
	register(TunnelProbeFailWindow, KindDuration, int64(60*time.Second),
		"how long a liveness ping may stay unanswered before it counts as a FAILED probe; a tunnel is retired only when it is BOTH silent for the hard-dead window and has a failed probe, so a local dataplane stall no longer retires healthy standbys")
	register(TunnelRTTAlpha, KindRatio, ratio(0.25),
		"weight of each new ping in a tunnel's RTT EWMA")
	register(TunnelPromoteInterval, KindDuration, int64(5*time.Second),
		"how often the promoter considers a standby/active swap")
	register(TunnelPromoteMargin, KindRatio, ratio(1.25),
		"how much better a standby must measure before it may swap in")
	register(TunnelPromoteHold, KindDuration, int64(15*time.Second),
		"how long an advantage must hold before the swap fires")
	register(TunnelParkMinHold, KindDuration, int64(30*time.Second),
		"how long a parked tunnel stays out of the candidate set")
	register(TunnelGoodputAlpha, KindRatio, ratio(0.25),
		"weight of each carrying window in a tunnel's delivered-goodput EWMA")
	register(TunnelGoodputFresh, KindDuration, int64(2*time.Minute),
		"how long a tunnel's measured goodput stays usable for a promotion decision; past it the tunnel is unmeasured again and the audition re-measures it")
	register(TunnelGoodputMinWindows, KindCount, 2,
		"carrying windows a tunnel needs before its goodput counts as measured")
	register(TunnelPromoteGoodputMargin, KindRatio, ratio(1.5),
		"how much more a standby must have been measured DELIVERING than the weakest active before it may swap in")
	register(TunnelPromoteQuietBytes, KindBytes, 256<<10,
		"bytes an active tunnel may move between two promoter ticks and still count as idle; above it the tunnel is mid-transfer and is never parked")
	register(TunnelPromoteIdleBps, KindBytes, 64<<10,
		"measured goodput at or above which an active tunnel counts as PRODUCTIVE, so a lower round trip alone can never park it")
	register(TunnelAuditionWindow, KindDuration, int64(30*time.Second),
		"how long an audition offer stands before it expires")
	register(TunnelAuditionEvery, KindDuration, int64(60*time.Second),
		"minimum gap between two auditions of the same tunnel")
	register(TunnelAuditionParallel, KindCount, 3,
		"how many standby tunnels may audition AT ONCE while nothing is busy; one at a time measured a pool of eight in eight minutes of idleness, longer than the gap between two transfers ever is")
	register(TunnelPriorRefresh, KindDuration, int64(30*time.Second),
		"how often the app re-reads its tunnels' capacity PRIOR (the per-hop transport throughput) from the visor")
	register(TunnelExitOpenPenalty, KindDuration, int64(10*time.Second),
		"how long a tunnel sits out the picks after an exit open timed out")
	register(TunnelMeterSampleMin, KindDuration, int64(500*time.Millisecond),
		"shortest interval a tunnel capacity sample is taken over")
	register(TunnelMeterCapDecay, KindRatio, ratio(0.9),
		"per-sample decay applied to a busy tunnel's capacity estimate")
	register(TunnelMeterFresh, KindDuration, int64(2*time.Second),
		"how long a busy window's capacity estimate stays authoritative")
	register(TunnelSnubAfter, KindDuration, int64(20*time.Second),
		"no byte and no ack for this long, with work outstanding, snubs a tunnel (floored at 2x its smoothed RTT; kept above the longest measured reorder-wedge clear so a head-of-line-blocked tunnel is not re-issued)")
	register(TunnelExitOpenTimeout, KindDuration, int64(15*time.Second),
		"how long a new stream waits for the exit to answer its SOCKS5 greeting before the tunnel is benched (floored at tunnel.exit_open_rtt_factor x its smoothed RTT)")
	register(TunnelExitOpenRTTFactor, KindCount, 4,
		"multiple of a tunnel's smoothed RTT the exit-open wait is floored at, so a slow path is not cut at tunnel.exit_open_timeout")
	register(TunnelFirstByteTimeout, KindDuration, int64(10*time.Second),
		"how long a :443 stream may wait for its first reply byte after the browser spoke before it is cut and counted against the exit (floored at tunnel.exit_open_rtt_factor x its smoothed RTT; 0 = off)")
	register(TunnelSnubHold, KindDuration, int64(10*time.Second),
		"how long a snubbed tunnel sits out before it is re-tried with ONE chunk")
	register(TunnelDepthMargin, KindDuration, int64(50*time.Millisecond),
		"added to a tunnel's RTT in the bandwidth-delay queue depth")
	// Live twin of --tunnels (default skyenv.SkysocksClientTunnels). Setting it grows or
	// shrinks the active set on the next tick without a restart.
	register(TunnelCount, KindCount, 2,
		"size of the ACTIVE tunnel set; overrides --tunnels once set, reconciled by promote/park on the next tick")

	// Limit on the first tunnel's route-group dial before falling back to AppDirect, so it
	// cannot cost the session. It does not bound other dials or an explicit --routed.
	register(TunnelGroupDialCeiling, KindDuration, int64(20*time.Second),
		"how long the first tunnel may spend forming a route group before the dial decays to a direct session")

	register(TunnelRTTMinWindow, KindDuration, int64(30*time.Second),
		"how far back the promoter's minimum-RTT statistic looks; matches tunnel.park_min_hold so a tunnel must look worse for at least as long as a park lasts before one is taken")
	register(TunnelRTTSamplesCap, KindCount, 64,
		"most raw ping samples kept per tunnel in the minimum-RTT window")
	register(TunnelFreezeActive, KindBool, boolVal(false),
		"hold the ACTIVE set's membership still: the promoter makes no discretionary promotion or park. A dead active tunnel is still failed over, and pool.freeze's own hold (which also stops the pool filling or shrinking) is independent of this one")
	register(TunnelAdoptReserves, KindBool, boolVal(true),
		"when the active set needs another tunnel, turn a leg reserve (a chain the router split out of a tunnel back into packet-level standby) into a stream-level tunnel instead of dialing one, whenever it ranks at least as well as the best own standby or there is no own standby; off = promote own standbys and dial only")
	register(TunnelAdoptRefusedHold, KindDuration, int64(5*time.Minute),
		"how long the client stops adopting leg reserves after an adoption failed; a refusal is a property of the exit (an older build, no CapLegRehome), so every other reserve would be refused the same way")

	// Per-app mux cap and width, read on dial so one app's legs do not affect others.
	// 0 inherits the visor-wide value.
	registerZeroable(MuxCap, 0,
		"ceiling on the mux legs this app's dials ask for (0 = the visor-wide adaptive ceiling)")
	registerZeroable(MuxWidth, 0,
		"mux legs this app's dials ask for (0 = the visor-wide adaptive width)")

	register(RangePort, KindCount, 80,
		"destination port the splitter treats as plaintext HTTP; overrides --range-port once set")
	register(RangeClassifyTimeout, KindDuration, int64(5*time.Second),
		"how long a range-port connection may stay silent before it is spliced as non-HTTP")

	register(ChunkMaxBytes, KindBytes, 4<<20,
		"range-split chunk ceiling; overrides --range-chunk-kib once set")
	register(ChunkConcurrency, KindCount, 8,
		"concurrent range-split chunk fetches; overrides --range-concurrency once set")
	register(ChunkTunnelConcurrency, KindCount, 4,
		"chunks one tunnel may carry at once on a split download the spread policy steers")
	register(ChunkProbeBytes, KindBytes, 2<<20,
		"bytes chunk0 asks for — the size probe, and the no-split threshold")
	register(ChunkMinBytes, KindBytes, 1<<20,
		"smallest chunk the planner will produce")
	register(ChunkPerTunnel, KindCount, 2,
		"chunks the planner aims to give each active tunnel")
	register(ChunkRetryBudget, KindDuration, int64(15*time.Second),
		"how long a failed chunk keeps being refetched before it gives up")
	register(ChunkIdleTimeout, KindDuration, int64(15*time.Second),
		"rolling no-progress deadline on a chunk body read")
	register(RelayQuietTimeout, KindDuration, int64(5*time.Minute),
		"how long an origin may stay silent on a request that is not split")
	register(ChunkFreeRetries, KindCount, 8,
		"refetches a tunnel death may buy a chunk without charging its budget")
	register(ChunkOutstandingFactor, KindCount, 2,
		"outstanding chunk buffers as a multiple of the fetch concurrency")
	register(ChunkDepthDynamic, KindBool, 0,
		"size the per-tunnel chunk depth from each tunnel's bandwidth-delay product instead of chunk.per_tunnel")
	register(ChunkDepthMin, KindCount, 2,
		"floor on the dynamic per-tunnel depth (the fixed depth it replaces)")
	register(ChunkDepthMax, KindCount, 8,
		"ceiling on the dynamic per-tunnel depth")

	register(UploadStripeMinBytes, KindBytes, 4<<20,
		"smallest POST body addressed in chunks rather than sent as one stream")
	register(UploadChunkBytes, KindBytes, 4<<20,
		"CEILING on one striped-upload chunk; the size is planned from the object under it")
	register(UploadMemBytes, KindBytes, 32<<20,
		"ceiling on the upload chunk buffers alive at once, whatever the body size")
	register(UploadConcurrency, KindCount, 4,
		"chunks one tunnel may carry at once on a striped upload")
	register(UploadReplayMaxBytes, KindBytes, 8<<20,
		"largest generic POST body remembered so it can be replayed on another tunnel")
	register(UploadProbeTTL, KindDuration, int64(5*time.Minute),
		"how long an origin's X-Chunked-Upload answer is trusted")
	register(UploadAckTimeout, KindDuration, int64(60*time.Second),
		"how long a chunk waits for its ack once its body is out")
	register(UploadIdleTimeout, KindDuration, int64(30*time.Second),
		"rolling no-progress deadline on a chunk body write")
	register(UploadDurableWait, KindDuration, int64(5*time.Second),
		"how long an acked chunk waits for the sink's prefix to reach it before it is re-sent")
	register(UploadResendPasses, KindCount, 3,
		"passes one chunk may be sent again because the sink's prefix never reached it")
	register(UploadEarlyTries, KindCount, 20,
		"425s one chunk may wait out before the upload gives up")
	register(UploadEarlyWaitMax, KindDuration, int64(5*time.Second),
		"ceiling on the Retry-After a 425 may impose")
	register(UploadBusyBackoff, KindDuration, int64(time.Second),
		"wait between retries when the sink answers 503, its sessions all taken")
	register(UploadBusyTries, KindCount, 3,
		"503s one chunk waits out before the upload fails")
	register(UploadCutTries, KindCount, 1,
		"times one chunk is sent again after the sink refused it as short — the body was cut in flight, not by the sink")
	register(UploadReplayTries, KindCount, 2,
		"times a generic POST may be replayed after its tunnel died uncommitted")
	register(UploadDepthDynamic, KindBool, boolVal(false),
		"size the per-tunnel upload depth from the bandwidth-delay product instead of upload.concurrency; shares chunk.depth_min/max and tunnel.depth_margin")
	register(UploadBurstPlan, KindBool, boolVal(true),
		"place a striped upload whose chunks are ALL admitted at once by measured upload capacity and RTT, keeping the object's last chunk off the slow route")

	// Spread policy (docs/design/route-spread-policy.md). Cap 0.4 and floor 3 ship on,
	// endgame stays off, and weight is by capacity.
	register(SpreadMaxShare, KindRatio, ratio(0.4),
		"largest fraction of one object's bytes any single route may carry (1 = uncapped)")
	registerZeroable(SpreadMinRoutes, 3,
		"routes an object must be spread over, promoting standbys to reach it (0 = no floor)")
	register(SpreadEndgame, KindBool, boolVal(false),
		"duplicate the last chunks on the fastest idle route and take the first to finish")
	registerEnum(SpreadWeight, []string{SpreadWeightRate, SpreadWeightEven}, 0,
		"how a route's share is chosen: rate = proportional to measured capacity, even = equal")
}

func lookup(name string) *knob {
	mu.RLock()
	k := knobs[name]
	mu.RUnlock()
	return k
}

// Raw returns the knob's current int64 payload, or 0 for an unknown name.
func Raw(name string) int64 {
	if k := lookup(name); k != nil {
		return k.cur.Load()
	}
	return 0
}

// Bytes reads a KindBytes knob.
func Bytes(name string) int64 { return Raw(name) }

// Count reads a KindCount knob.
func Count(name string) int { return int(Raw(name)) }

// Dur reads a KindDuration knob.
func Dur(name string) time.Duration { return time.Duration(Raw(name)) }

// Bool reads a KindBool knob.
func Bool(name string) bool { return Raw(name) != 0 }

// Ratio reads a KindRatio knob.
func Ratio(name string) float64 { return math.Float64frombits(uint64(Raw(name))) } //nolint:gosec

// Enum reads a KindEnum knob as the value's name; "" for an unknown knob or an
// index the catalog does not hold.
func Enum(name string) string {
	k := lookup(name)
	if k == nil {
		return ""
	}
	i := k.cur.Load()
	if i < 0 || i >= int64(len(k.def.Enum)) {
		return ""
	}
	return k.def.Enum[i]
}

// Strings reads a KindList knob. The returned slice is the live payload and
// must not be mutated by the caller.
func Strings(name string) []string {
	k := lookup(name)
	if k == nil {
		return nil
	}
	if p := k.list.Load(); p != nil {
		return *p
	}
	return nil
}

// ListKnob reports whether the knob carries a token list, which a `key=value` parser needs
// to pick the map for the value.
func ListKnob(name string) bool {
	k := lookup(name)
	return k != nil && k.def.Kind == KindList
}

// ExplicitlySet reports whether the knob was set, even to its default. Sites that override
// a boot flag use it to decide which wins.
func ExplicitlySet(name string) bool {
	if k := lookup(name); k != nil {
		return k.set.Load()
	}
	return false
}

// Version counts applications that changed something. A caller that resets a
// ticker on change compares it across pulls.
func Version() uint64 { return version.Load() }

// Catalog lists every knob, name-sorted, with its compiled default.
func Catalog() []Def {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Def, 0, len(knobs))
	for _, n := range order {
		out = append(out, knobs[n].def)
	}
	slices.SortFunc(out, func(a, b Def) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

// Entry is one row of a Snapshot.
type Entry struct {
	Def
	// Value is the current payload, Set says whether it was explicitly set.
	Value int64 `json:"-"`
	Set   bool  `json:"set"`
	// Text is the rendered payload of a KindList knob, empty for every other
	// kind (whose payload is Value).
	Text string `json:"text,omitempty"`
}

// Snapshot returns every knob's current value, name-sorted.
func Snapshot() []Entry {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Entry, 0, len(knobs))
	for _, n := range order {
		k := knobs[n]
		e := Entry{Def: k.def, Value: k.cur.Load(), Set: k.set.Load()}
		if k.def.Kind == KindList {
			if p := k.list.Load(); p != nil {
				e.Text = strings.Join(*p, ",")
			}
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b Entry) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

// Apply installs vals wholesale, so an absent knob reverts to its default and unknown
// names are ignored. It reports a change and bumps Version.
func Apply(vals map[string]int64) bool {
	mu.RLock()
	defer mu.RUnlock()
	changed := false
	for _, n := range order {
		k := knobs[n]
		if k.def.Kind == KindList {
			// List knobs are installed by ApplyText. Skipping them keeps one pull's two halves from
			// clearing each other's IsSet.
			continue
		}
		v, ok := vals[n]
		if !ok {
			v = k.def.Default
		}
		// Both swaps ALWAYS run: || would short-circuit the second one away the
		// moment the value moved, leaving IsSet stale.
		valMoved := k.cur.Swap(v) != v
		setMoved := k.set.Swap(ok) != ok
		if valMoved || setMoved {
			changed = true
		}
	}
	if changed {
		version.Add(1)
	}
	return changed
}

// ApplyText is Apply for KindList knobs, where absent means empty. Malformed entries are
// dropped, not refused, so a newer visor cannot stall an app. It reports a change.
func ApplyText(text map[string]string) bool {
	mu.RLock()
	defer mu.RUnlock()
	changed := false
	for _, n := range order {
		k := knobs[n]
		if k.def.Kind != KindList {
			continue
		}
		next := splitList(text[n])
		prev := k.list.Load()
		if prev == nil && len(next) == 0 {
			continue
		}
		if prev != nil && equalList(*prev, next) {
			continue
		}
		k.list.Store(&next)
		k.set.Store(len(next) > 0)
		changed = true
	}
	if changed {
		version.Add(1)
	}
	return changed
}

func equalList(a, b []string) bool {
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

// splitList splits on commas, trims spaces and drops empties. Lowercasing is left to the
// use site.
func splitList(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ParseList validates and normalizes a KindList value. A pool.exclude_pks entry must be a
// full 66-hex public key, as a truncated one would silently exclude nothing.
func ParseList(name, raw string) (string, error) {
	k := lookup(name)
	if k == nil {
		return "", fmt.Errorf("unknown setting %q", name)
	}
	if k.def.Kind != KindList {
		return "", fmt.Errorf("%s: not a list setting", name)
	}
	toks := splitList(raw)
	for i, t := range toks {
		if name == PoolExcludePKs {
			if len(t) != 66 {
				return "", fmt.Errorf("%s: %q is not a 66-character public key (never abbreviate a key here)", name, t)
			}
			if _, err := hex.DecodeString(t); err != nil {
				return "", fmt.Errorf("%s: %q is not hex: %w", name, t, err)
			}
		}
		toks[i] = strings.ToLower(t)
	}
	return strings.Join(toks, ","), nil
}

// Reset returns every knob to its compiled default.
func Reset() bool {
	numeric := Apply(nil)
	text := ApplyText(nil)
	return numeric || text
}

// Parse turns a human value into the int64 payload. Bytes accept IEC/SI suffixes (4MiB),
// durations Go syntax, ratios a float and counts an integer.
func Parse(name, raw string) (int64, error) {
	k := lookup(name)
	if k == nil {
		return 0, fmt.Errorf("unknown setting %q", name)
	}
	if k.def.Kind == KindList {
		return 0, fmt.Errorf("%s: a list setting, parse it with ParseList", name)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("%s: empty value", name)
	}
	switch k.def.Kind {
	case KindDuration:
		d, err := time.ParseDuration(raw)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		if d <= 0 {
			return 0, fmt.Errorf("%s: must be positive, got %s", name, d)
		}
		return int64(d), nil
	case KindBytes:
		v, err := parseBytes(raw)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		if v <= 0 {
			return 0, fmt.Errorf("%s: must be positive, got %d", name, v)
		}
		return v, nil
	case KindCount:
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		if v < 0 || (v == 0 && !k.zeroOK) {
			return 0, fmt.Errorf("%s: must be positive, got %d", name, v)
		}
		return v, nil
	case KindBool:
		switch strings.ToLower(raw) {
		case "true", "yes", "on", "1":
			return 1, nil
		case "false", "no", "off", "0":
			return 0, nil
		}
		return 0, fmt.Errorf("%s: want true or false, got %q", name, raw)
	case KindEnum:
		for i, v := range k.def.Enum {
			if strings.EqualFold(raw, v) {
				return int64(i), nil
			}
		}
		return 0, fmt.Errorf("%s: want one of %s, got %q", name, strings.Join(k.def.Enum, "|"), raw)
	case KindRatio:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		if f <= 0 || math.IsInf(f, 0) || math.IsNaN(f) {
			return 0, fmt.Errorf("%s: must be a positive finite number, got %q", name, raw)
		}
		return ratio(f), nil
	}
	return 0, fmt.Errorf("%s: unhandled kind %q", name, k.def.Kind)
}

// Format renders a payload the way Parse accepts it back — Format then Parse
// is the identity on every kind.
func Format(name string, v int64) string {
	k := lookup(name)
	if k == nil {
		return strconv.FormatInt(v, 10)
	}
	switch k.def.Kind {
	case KindList:
		return strings.Join(Strings(name), ",")
	case KindDuration:
		return time.Duration(v).String()
	case KindBytes:
		return formatBytes(v)
	case KindBool:
		return strconv.FormatBool(v != 0)
	case KindRatio:
		return strconv.FormatFloat(math.Float64frombits(uint64(v)), 'g', -1, 64) //nolint:gosec
	case KindCount:
		return strconv.FormatInt(v, 10)
	case KindEnum:
		if v >= 0 && v < int64(len(k.def.Enum)) {
			return k.def.Enum[v]
		}
		return strconv.FormatInt(v, 10)
	}
	return strconv.FormatInt(v, 10)
}

var byteUnits = []struct {
	suffix string
	mult   int64
}{
	{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
	{"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3},
	{"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10},
	{"B", 1},
}

func parseBytes(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	for _, u := range byteUnits {
		if len(s) > len(u.suffix) && strings.EqualFold(s[len(s)-len(u.suffix):], u.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSpace(s[:len(s)-len(u.suffix)]), 64)
			if err != nil {
				return 0, err
			}
			return int64(n * float64(u.mult)), nil
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

func formatBytes(v int64) string {
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
		if v >= u.mult && v%u.mult == 0 {
			return strconv.FormatInt(v/u.mult, 10) + u.suffix
		}
	}
	return strconv.FormatInt(v, 10)
}
