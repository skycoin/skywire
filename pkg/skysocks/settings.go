// Package skysocks pkg/skysocks/settings.go c4-app-proxy
//
// The client's side of the live settings surface. The registry itself lives in
// pkg/skysocks/skysettings (import-free, so the CLI can read the catalog); this
// file is the seam between it and the client:
//
//   - the accessors the use sites read, each defaulting to the constant the
//     package compiled with, so an unset client is byte-for-byte today's;
//   - pullSettings, hung on the keepalive loop's existing RTT tick — the app is
//     the RPC client, so the running app PULLS what the visor holds for it.
//
// The two range-split knobs are OVERRIDES rather than plain values: chunk size
// and concurrency already have boot flags (--range-chunk-kib,
// --range-concurrency), so the knob wins only once it has been explicitly set.
package skysocks

import (
	"time"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

func setPoolFillInterval() time.Duration {
	return skysettings.Dur(skysettings.PoolFillInterval)
}
func setPoolRetryBackoffBase() time.Duration {
	return skysettings.Dur(skysettings.PoolRetryBackoffMin)
}
func setPoolRetryBackoffMax() time.Duration {
	return skysettings.Dur(skysettings.PoolRetryBackoffMax)
}
func setPoolRetryRounds() int { return skysettings.Count(skysettings.PoolRetryRounds) }

// The three shape knobs. pool.size and tunnel.count are OVERRIDES of the boot
// flags (--standby-pool, --tunnels) in the same sense as the range-split pair:
// unset, the flag the app was started with still wins; set, they are what the
// client reconciles to on the next tick.
func setPoolSize() int    { return skysettings.Count(skysettings.PoolSize) }
func setPoolSizeCap() int { return skysettings.Count(skysettings.PoolSizeCap) }
func setTunnelCount() int { return skysettings.Count(skysettings.TunnelCount) }
func setPoolFreeze() bool { return skysettings.Bool(skysettings.PoolFreeze) }
func poolExcludePKs() []string {
	return skysettings.Strings(skysettings.PoolExcludePKs)
}
func poolRequireTpTypes() []string {
	return skysettings.Strings(skysettings.PoolRequireTpTypes)
}
func setStandbyRTTStale() time.Duration {
	return skysettings.Dur(skysettings.PoolStandbyRTTStale)
}

func setTunnelRTTProbeInterval() time.Duration {
	return skysettings.Dur(skysettings.TunnelProbeInterval)
}
func setLivenessProbeInterval() time.Duration {
	return skysettings.Dur(skysettings.TunnelLivenessInterval)
}
func setTunnelRTTAlpha() float64 { return skysettings.Ratio(skysettings.TunnelRTTAlpha) }
func setTunnelPromoteInterval() time.Duration {
	return skysettings.Dur(skysettings.TunnelPromoteInterval)
}
func setTunnelPromoteMargin() float64 { return skysettings.Ratio(skysettings.TunnelPromoteMargin) }
func setTunnelPromoteHold() time.Duration {
	return skysettings.Dur(skysettings.TunnelPromoteHold)
}
func setTunnelParkMinHold() time.Duration {
	return skysettings.Dur(skysettings.TunnelParkMinHold)
}
func setTunnelRTTMinWindow() time.Duration {
	return skysettings.Dur(skysettings.TunnelRTTMinWindow)
}
func setTunnelRTTSamplesCap() int { return skysettings.Count(skysettings.TunnelRTTSamplesCap) }

// tunnelFreezeActive is the promoter's own hold: no discretionary promotion or
// park while it is set, independent of pool.freeze (which also stops the pool
// filling or shrinking). A dead active tunnel is still failed over either way.
func tunnelFreezeActive() bool { return skysettings.Bool(skysettings.TunnelFreezeActive) }

// The capacity-aware half of the promotion rule (tunnel_promoter.go). Every
// one of these is a knob rather than a constant because the numbers they carry
// are exactly the ones a rig sweep has to move: the margin a swap needs, how
// long a measurement stays good, how much traffic counts as mid-transfer, and
// where "productive" starts.

func setTunnelGoodputAlpha() float64 {
	return skysettings.Ratio(skysettings.TunnelGoodputAlpha)
}
func setTunnelGoodputFresh() time.Duration {
	return skysettings.Dur(skysettings.TunnelGoodputFresh)
}
func setTunnelGoodputMinWindows() int {
	return skysettings.Count(skysettings.TunnelGoodputMinWindows)
}
func setTunnelPromoteGoodputMargin() float64 {
	return skysettings.Ratio(skysettings.TunnelPromoteGoodputMargin)
}
func setTunnelPromoteQuietBytes() int64 {
	return skysettings.Bytes(skysettings.TunnelPromoteQuietBytes)
}
func setTunnelPromoteIdleBps() int64 {
	return skysettings.Bytes(skysettings.TunnelPromoteIdleBps)
}
func setTunnelAuditionWindow() time.Duration {
	return skysettings.Dur(skysettings.TunnelAuditionWindow)
}
func setTunnelAuditionEvery() time.Duration {
	return skysettings.Dur(skysettings.TunnelAuditionEvery)
}
func setTunnelAuditionParallel() int {
	return skysettings.Count(skysettings.TunnelAuditionParallel)
}
func setTunnelPriorRefresh() time.Duration {
	return skysettings.Dur(skysettings.TunnelPriorRefresh)
}
func setExitOpenPenalty() time.Duration {
	return skysettings.Dur(skysettings.TunnelExitOpenPenalty)
}
func setExitOpenTimeout() time.Duration {
	return skysettings.Dur(skysettings.TunnelExitOpenTimeout)
}
func setFirstByteTimeout() time.Duration {
	return skysettings.Dur(skysettings.TunnelFirstByteTimeout)
}
func setExitOpenRTTFactor() int        { return skysettings.Count(skysettings.TunnelExitOpenRTTFactor) }
func setMeterSampleMin() time.Duration { return skysettings.Dur(skysettings.TunnelMeterSampleMin) }
func setMeterCapDecay() float64        { return skysettings.Ratio(skysettings.TunnelMeterCapDecay) }
func setMeterFresh() time.Duration     { return skysettings.Dur(skysettings.TunnelMeterFresh) }

func setChunkProbeBytes() int64 { return skysettings.Bytes(skysettings.ChunkProbeBytes) }
func setChunkMinBytes() int64   { return skysettings.Bytes(skysettings.ChunkMinBytes) }
func setChunkPerTunnel() int    { return skysettings.Count(skysettings.ChunkPerTunnel) }
func setChunkTunnelConcurrency() int {
	return skysettings.Count(skysettings.ChunkTunnelConcurrency)
}
func setChunkRetryBudget() time.Duration { return skysettings.Dur(skysettings.ChunkRetryBudget) }
func setChunkIdleTimeout() time.Duration { return skysettings.Dur(skysettings.ChunkIdleTimeout) }

// setRelayQuietTimeout is long because long polls and slow origins are quiet for
// minutes. It is there because an old exit never says that the origin is done.
func setRelayQuietTimeout() time.Duration { return skysettings.Dur(skysettings.RelayQuietTimeout) }
func setChunkFreeRetries() int            { return skysettings.Count(skysettings.ChunkFreeRetries) }
func setChunkOutstandingFactor() int {
	return skysettings.Count(skysettings.ChunkOutstandingFactor)
}
func setRangeClassifyTimeout() time.Duration {
	return skysettings.Dur(skysettings.RangeClassifyTimeout)
}

// rsChunkSize is the range-split chunk ceiling in force: the knob when it has
// been set, otherwise whatever --range-chunk-kib configured this client with.
func (c *Client) rsChunkSize() int64 {
	if skysettings.ExplicitlySet(skysettings.ChunkMaxBytes) {
		return skysettings.Bytes(skysettings.ChunkMaxBytes)
	}
	return c.rs.chunkSize
}

// rsPlainPort is the destination port the splitter treats as plaintext HTTP:
// the knob when it has been set, otherwise whatever --range-port configured.
// Read per request, so moving it live moves the very next GET.
func (c *Client) rsPlainPort() int {
	if skysettings.ExplicitlySet(skysettings.RangePort) {
		return skysettings.Count(skysettings.RangePort)
	}
	return c.rs.plainPort
}

// rsConcurrency is the range-split fetch concurrency in force; see rsChunkSize.
func (c *Client) rsConcurrency() int {
	if skysettings.ExplicitlySet(skysettings.ChunkConcurrency) {
		return skysettings.Count(skysettings.ChunkConcurrency)
	}
	return c.rs.concurrency
}

// pullSettings fetches the settings the visor holds for this app and installs
// them. It rides the keepalive loop's existing RTT tick — no new goroutine, no
// new timer, nothing to run on a wasm build with no app RPC. The visor answers
// nothing when its version matches the one we report as applied, so the steady
// state is one empty round-trip per tick.
//
// Reports whether anything changed, so the caller can re-cadence the tickers
// whose intervals are themselves knobs.
func (c *Client) pullSettings() bool {
	if c.appSettings == nil {
		return false
	}
	vals, text, ops, version, err := c.appSettings(c.settingsApplied, c.opsApplied)
	if err != nil {
		if c.appCl != nil {
			c.appCl.Log().Debugf("Pulling app settings failed: %v", err)
		}
		return false
	}
	c.applyOps(ops)
	if version == c.settingsApplied {
		return false
	}
	// Both halves of the answer ALWAYS run: || would skip the list knobs the
	// moment a numeric one moved.
	numeric := skysettings.Apply(vals)
	lists := skysettings.ApplyText(text)
	changed := numeric || lists
	c.settingsApplied = version
	if changed && c.appCl != nil {
		c.appCl.Log().Infof("Applied %d live setting(s) at version %d", len(vals)+len(text), version)
	}
	if changed {
		c.reconcileLiveKnobs()
	}
	return changed
}

// applyOps carries out the edge-triggered instructions the visor queued, in
// order, and records the highest sequence done so the next pull acks them. An
// op whose target is already gone is still acked: it asked for a tunnel to be
// closed, and a closed tunnel is the outcome either way.
func (c *Client) applyOps(ops []appserver.AppOp) {
	for _, op := range ops {
		if op.Seq <= c.opsApplied {
			continue
		}
		switch op.Kind {
		case appserver.AppOpCutTunnel:
			c.cutTunnel(routing.Port(op.Arg)) //nolint:gosec
		case appserver.AppOpConsumedTunnel:
			c.consumedTunnel(routing.Port(op.Arg)) //nolint:gosec
		default:
			if c.appCl != nil {
				c.appCl.Log().Warnf("Ignoring unknown app op %q (seq %d)", op.Kind, op.Seq)
			}
		}
		c.opsApplied = op.Seq
	}
}

// reconcileLiveKnobs applies the two knobs that describe a SHAPE rather than a
// value — the active tunnel count and the pool ceiling — to the tunnels the
// client is holding right now. Called on the tick a settings change lands, so
// `proxy settings tunnel.count=3` widens the active set by promoting from the
// pool instead of waiting for a restart.
func (c *Client) reconcileLiveKnobs() {
	if skysettings.ExplicitlySet(skysettings.TunnelCount) {
		if n := setTunnelCount(); n >= 1 {
			c.SetTunnelTarget(n)
		}
	}
	if skysettings.ExplicitlySet(skysettings.PoolSize) {
		c.SetStandbyPool(setPoolSize())
	}
	// The reconcile itself is deliberately allowed under pool.freeze: it is
	// the operator asking for a shape, not the promoter drifting toward one.
	c.reconcileActiveSet("live settings change")
}

// livenessInterval is the liveness-probe cadence in force: the knob when it has
// been set, otherwise the interval NewClient snapshotted (livenessProbeInterval,
// which tests move before constructing a client).
func (c *Client) livenessInterval() time.Duration {
	if skysettings.ExplicitlySet(skysettings.TunnelLivenessInterval) {
		return setLivenessProbeInterval()
	}
	return c.probeInterval
}

// The striped upload's knobs. The four the tests shrink (the stripe threshold,
// the chunk, the memory ceiling and the per-tunnel concurrency) are OVERRIDES
// in the same sense as the range-split pair: unset, the package var still wins,
// so a test that moves it is unaffected and a client that sets nothing uploads
// byte for byte as it does today. The rest read the knob directly, whose
// default is the constant they replaced.

func setUploadStripeMinBytes() int64 {
	if skysettings.ExplicitlySet(skysettings.UploadStripeMinBytes) {
		return skysettings.Bytes(skysettings.UploadStripeMinBytes)
	}
	return uploadStripeMinBytes
}

func setUploadChunkBytes() int64 {
	if skysettings.ExplicitlySet(skysettings.UploadChunkBytes) {
		return skysettings.Bytes(skysettings.UploadChunkBytes)
	}
	return uploadChunkBytes
}

func setUploadMemBytes() int64 {
	if skysettings.ExplicitlySet(skysettings.UploadMemBytes) {
		return skysettings.Bytes(skysettings.UploadMemBytes)
	}
	return uploadMemBytes
}

func setUploadConcurrency() int {
	if skysettings.ExplicitlySet(skysettings.UploadConcurrency) {
		return skysettings.Count(skysettings.UploadConcurrency)
	}
	return uploadConcurrency
}

func setUploadReplayMaxBytes() int64 {
	if skysettings.ExplicitlySet(skysettings.UploadReplayMaxBytes) {
		return skysettings.Bytes(skysettings.UploadReplayMaxBytes)
	}
	return uploadReplayMaxBytes
}

// The spread policy's four knobs (spread.go). They are read as one snapshot
// per object by spreadPolicyNow, never per chunk.

func setSpreadMaxShare() float64 { return skysettings.Ratio(skysettings.SpreadMaxShare) }
func setSpreadMinRoutes() int    { return skysettings.Count(skysettings.SpreadMinRoutes) }
func setSpreadEndgame() bool     { return skysettings.Bool(skysettings.SpreadEndgame) }
func setSpreadWeight() string    { return skysettings.Enum(skysettings.SpreadWeight) }

func setUploadProbeTTL() time.Duration { return skysettings.Dur(skysettings.UploadProbeTTL) }
func setUploadAckTimeout() time.Duration {
	return skysettings.Dur(skysettings.UploadAckTimeout)
}
func setUploadIdleTimeout() time.Duration {
	return skysettings.Dur(skysettings.UploadIdleTimeout)
}
func setUploadDurableWait() time.Duration {
	return skysettings.Dur(skysettings.UploadDurableWait)
}
func setUploadResendPasses() int { return skysettings.Count(skysettings.UploadResendPasses) }
func setUploadEarlyTries() int   { return skysettings.Count(skysettings.UploadEarlyTries) }
func setUploadEarlyWaitMax() time.Duration {
	return skysettings.Dur(skysettings.UploadEarlyWaitMax)
}
func setUploadBusyBackoff() time.Duration {
	return skysettings.Dur(skysettings.UploadBusyBackoff)
}
func setUploadBusyTries() int   { return skysettings.Count(skysettings.UploadBusyTries) }
func setUploadCutTries() int    { return skysettings.Count(skysettings.UploadCutTries) }
func setUploadReplayTries() int { return skysettings.Count(skysettings.UploadReplayTries) }

// uploadTunables is ONE coherent read of the three knobs the slot arithmetic
// mixes. Its chunk is upload.chunk_bytes as read — the CEILING; the stripe's
// tunables() replaces it with the size planned for the object in hand.
// slots() divides the memory ceiling by the chunk size and subtracts a
// headroom counted in the same chunks, so each of those numbers has to come
// from the same instant: a settings pull landing between the two reads would
// otherwise divide the sink's window by a new chunk size and subtract a
// headroom measured in the old one, and the result is the over-subscription
// that makes the sink evict an already-acked chunk.
type uploadTunables struct {
	chunk       int64
	mem         int64
	concurrency int
}

func uploadSnapshot() uploadTunables {
	return uploadTunables{
		chunk:       setUploadChunkBytes(),
		mem:         setUploadMemBytes(),
		concurrency: setUploadConcurrency(),
	}
}

// perTunnel is how many chunks one tunnel may carry at once, floored at 1 so a
// knob set to zero cannot stall every upload.
func (t uploadTunables) perTunnel() int {
	if t.concurrency < 1 {
		return 1
	}
	return t.concurrency
}

// The snub and bandwidth-delay-depth knobs (tunnel_snub.go). The two
// depth_dynamic flags default to FALSE, so a client that sets nothing keeps
// today's fixed depths exactly — the operator turns the mechanism on live and
// the default moves only once a rig row says it should.

func setTunnelSnubAfter() time.Duration {
	return skysettings.Dur(skysettings.TunnelSnubAfter)
}
func setTunnelSnubHold() time.Duration {
	return skysettings.Dur(skysettings.TunnelSnubHold)
}
func setTunnelDepthMargin() time.Duration {
	return skysettings.Dur(skysettings.TunnelDepthMargin)
}
func setChunkDepthDynamic() bool  { return skysettings.Bool(skysettings.ChunkDepthDynamic) }
func setUploadDepthDynamic() bool { return skysettings.Bool(skysettings.UploadDepthDynamic) }

// setUploadBurstPlan is the ONE knob of the burst placement, and it defaults
// to TRUE: the behavior it replaces is the defect (a 10 MB upload placing a
// chunk on a route four times slower than the one beside it), not a baseline
// worth reproducing. Off, a striped upload places every chunk through the
// picker exactly as it did.
func setUploadBurstPlan() bool { return skysettings.Bool(skysettings.UploadBurstPlan) }
func setChunkDepthMin() int    { return skysettings.Count(skysettings.ChunkDepthMin) }
func setChunkDepthMax() int    { return skysettings.Count(skysettings.ChunkDepthMax) }
