// Package skysocks pkg/skysocks/settings.go c4-app-proxy
//
// Client side of the live settings (registry in skysettings): accessors and pullSettings.
// Unset values keep compiled defaults, and range-split knobs override boot flags.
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

// pool.size and tunnel.count override the boot flags --standby-pool and --tunnels only
// when set, and the client reconciles to them on the next tick.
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

// tunnelFreezeActive stops discretionary promotion or park, apart from pool.freeze.
// A dead active tunnel is still failed over.
func tunnelFreezeActive() bool { return skysettings.Bool(skysettings.TunnelFreezeActive) }

// The capacity-aware half of the promotion rule (tunnel_promoter.go). These are knobs
// because a rig sweep has to move them.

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

// rsPlainPort is the port treated as plaintext HTTP, the knob if set, else --range-port.
// It is read per request, so a live change applies to the next GET.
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

// pullSettings installs the visor's settings for this app on the RTT tick. It reports
// whether anything changed so the caller can re-cadence tickers that are knobs.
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

// applyOps runs the visor's queued ops in order and records the highest sequence to ack.
// An op whose target is already gone is still acked.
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

// reconcileLiveKnobs applies the tunnel count and pool ceiling to the live tunnels on the
// tick a change lands, so no restart is needed.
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

// livenessInterval is the liveness-probe cadence, the knob if set, otherwise the value
// NewClient snapshotted from livenessProbeInterval.
func (c *Client) livenessInterval() time.Duration {
	if skysettings.ExplicitlySet(skysettings.TunnelLivenessInterval) {
		return setLivenessProbeInterval()
	}
	return c.probeInterval
}

// The striped upload's knobs. Stripe threshold, chunk, memory ceiling and concurrency
// override the package var only when set, so tests that move the var are unaffected.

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

// uploadTunables is one coherent read of the knobs the slot math mixes. A settings pull
// between reads would over-subscribe the sink and evict an acked chunk.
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

// The snub and bandwidth-delay depth knobs (tunnel_snub.go). Both depth_dynamic flags
// default to false, keeping fixed depths until a rig row justifies a change.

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

// setUploadBurstPlan is the one knob of burst placement and defaults to true, since the
// old behavior was the defect. Off, every chunk goes through the picker.
func setUploadBurstPlan() bool { return skysettings.Bool(skysettings.UploadBurstPlan) }
func setChunkDepthMin() int    { return skysettings.Count(skysettings.ChunkDepthMin) }
func setChunkDepthMax() int    { return skysettings.Count(skysettings.ChunkDepthMax) }
