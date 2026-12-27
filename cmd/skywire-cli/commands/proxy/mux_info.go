// Package skysocksc cmd/skywire-cli/commands/proxy/mux_info.go c4-vis-cli
package skysocksc

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	muxInfoApp      string
	muxInfoWatch    time.Duration
	muxInfoVerbose  bool
	muxInfoNDJSON   string
	muxInfoDuration time.Duration
)

func init() {
	muxInfoCmd.Flags().StringVarP(&muxInfoApp, "name", "n", "skysocks-client", "app name to query (e.g. skysocks-client, vpn-client)")
	muxInfoCmd.Flags().DurationVarP(&muxInfoWatch, "watch", "w", 0, "refresh interval; 0 prints once and exits (e.g. 1s, 500ms)")
	muxInfoCmd.Flags().BoolVarP(&muxInfoVerbose, "verbose", "v", false, "show full transport IDs (public keys are always printed in full)")
	muxInfoCmd.Flags().StringVar(&muxInfoNDJSON, "ndjson", "", "per-leg telemetry harness: stream NDJSON samples + lifecycle events to FILE ('-' for stdout); interval = --watch (default 1s)")
	muxInfoCmd.Flags().DurationVar(&muxInfoDuration, "duration", 0, "with --ndjson: stop after this long (0 = until ctrl+c)")
	addMuxSub(muxInfoCmd, "mux-info")
}

var muxInfoCmd = &cobra.Command{
	Use:   "info",
	Short: "Show per-mux-leg traffic for an active proxy session",
	Long: `Show per-mux-leg traffic for active route groups belonging to a named app.

Each row is one route within a mux'd route group. Sent/recv counts
are rg-scoped (only what this rg pushed through this leg) — distinct
from the transport-level totals 'tp ls' shows, which span all rg's
on that transport.

The query is local to this visor; what you see is your visor's view
of what it sent/received on each leg, not the peer's view.

Examples:
  skywire cli proxy mux info                    # one snapshot, default app
  skywire cli proxy mux info --watch 1s         # refresh every second
  skywire cli proxy mux info -n vpn-client      # query a different app
  skywire cli proxy mux info --json             # machine-readable`,
	DisableFlagsInUseLine: true,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		link := clirpc.NewReconnector(cmd.Flags(), rpcClient)
		defer link.Close() //nolint:errcheck
		poll := func() (infos []visorapi.MuxRouteGroupInfo, err error) {
			err = link.Call(func(c visorapi.API) (err error) {
				infos, err = c.RouteGroupMuxInfo(muxInfoApp)
				return err
			})
			return infos, err
		}
		counters := func() *muxCountersInfo {
			var snap *visorapi.StateSnapshot
			err := link.Call(func(c visorapi.API) (err error) {
				snap, err = c.StateSnapshotProjected([]string{"mux"})
				return err
			})
			if err != nil {
				return nil
			}
			return muxCountersFrom(snap)
		}

		// Per-leg telemetry harness: NDJSON stream for the routing-policy rig.
		if muxInfoNDJSON != "" {
			runMuxTelemetry(cmd, func() (any, error) { return poll() })
			return
		}

		// One-shot
		if muxInfoWatch <= 0 {
			infos, err := poll()
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("RouteGroupMuxInfo: %w", err))
			}
			newMuxRateTracker().render(cmd, infos)
			printMuxCounters(cmd, counters())
			return
		}

		// Watch mode: clear screen between refreshes for a top-style view.
		// First emit fires immediately, then every muxInfoWatch. One tracker
		// lives across ticks so it can derive per-leg throughput from the byte
		// deltas between polls.
		ticker := time.NewTicker(muxInfoWatch)
		defer ticker.Stop()
		tracker := newMuxRateTracker()
		// The JSON output is one document for each refresh and nothing else.
		screen := !cliout.MachineMode(cmd)
		for {
			infos, err := poll()
			if screen {
				cmdutil.Print("\033[H\033[2J") // clear screen
			}
			if err != nil {
				cmdutil.Eprintf("RouteGroupMuxInfo: %v\n", err)
			} else {
				tracker.render(cmd, infos)
				printMuxCounters(cmd, counters())
			}
			if screen {
				cmdutil.Printf("\n[refresh %s — ctrl+c to stop]\n", muxInfoWatch)
			}
			<-ticker.C
		}
	},
}

// muxCountersInfo mirrors router.MuxCounters' JSON shape — the whole-router
// tunnel-promotion / leg-re-home / forward-fan-out counters `visor state
// --select mux` also carries as mux_counters. Printed next to the per-leg
// table above rather than fetched via a second RPC surface for the same data.
type muxCountersInfo struct {
	TunnelPromotions      uint64 `json:"tunnel_promotions"`
	LegRehomesSent        uint64 `json:"leg_rehomes_sent"`
	LegRehomesReceived    uint64 `json:"leg_rehomes_received"`
	LegRehomesAcked       uint64 `json:"leg_rehomes_acked"`
	LegRehomesFailed      uint64 `json:"leg_rehomes_failed"`
	LegSplitsSent         uint64 `json:"leg_splits_sent"`
	LegSplitsReceived     uint64 `json:"leg_splits_received"`
	LegSplitsAcked        uint64 `json:"leg_splits_acked"`
	LegSplitsFailed       uint64 `json:"leg_splits_failed"`
	ForwardFanoutEngaged  uint64 `json:"forward_fanout_engaged"`
	ForwardFanoutReleased uint64 `json:"forward_fanout_released"`
	AEADFailures          uint64 `json:"aead_failures"`
	DeliveryCRCFailures   uint64 `json:"delivery_crc_failures"`
}

// muxCountersFrom decodes the mux_counters field out of a *visor.StateSnapshot
// (passed as any to avoid importing the visor package here, matching render's
// round-trip below). Best-effort: an older visor, a nil snapshot, or a nil
// mux_counters all just yield nil rather than failing the command.
func muxCountersFrom(snap any) *muxCountersInfo {
	if snap == nil {
		return nil
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil
	}
	var wrapper struct {
		MuxCounters *muxCountersInfo `json:"mux_counters"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil
	}
	return wrapper.MuxCounters
}

// printMuxCounters prints the whole-router counters as a one-line human
// summary. In --json mode it prints NOTHING: the command's JSON output is the
// per-group array and must stay ONE document (bench/*.sh pipe it straight
// into jq; a second value after the array broke every leg assertion on
// 2026-09-22). The counters are already in `visor state --select mux`.
// A nil mc (older visor / RPC error) prints nothing.
func printMuxCounters(cmd *cobra.Command, mc *muxCountersInfo) {
	if mc == nil || cliout.JSONMode(cmd) {
		return
	}
	cmdutil.Printf("counters: promotions=%d  rehome sent/recv/acked/failed=%d/%d/%d/%d  split sent/recv/acked/failed=%d/%d/%d/%d  fanout engage/release=%d/%d  integrity aead/delivery-crc=%d/%d\n",
		mc.TunnelPromotions, mc.LegRehomesSent, mc.LegRehomesReceived, mc.LegRehomesAcked, mc.LegRehomesFailed,
		mc.LegSplitsSent, mc.LegSplitsReceived, mc.LegSplitsAcked, mc.LegSplitsFailed,
		mc.ForwardFanoutEngaged, mc.ForwardFanoutReleased, mc.AEADFailures, mc.DeliveryCRCFailures)
}

// muxRouteGroupInfo is a CLI-side mirror of visor.MuxRouteGroupInfo.
// We unmarshal the visor JSON into this rather than importing the
// visor package's struct because the json struct tags are the
// stable contract.
type muxRouteGroupInfo struct {
	Desc struct {
		DstPK   string `json:"dst_pk"`
		SrcPK   string `json:"src_pk"`
		DstPort int    `json:"dst_port"`
		SrcPort int    `json:"src_port"`
	} `json:"desc"`
	// FarEndPK is the PEER this route group reaches — the exit for a dialing
	// client. Desc.DstPK is the LOCAL visor on both sides (the setup node hands
	// each edge the descriptor pointing AT that edge), so rendering it as the
	// destination named this visor as its own exit. Empty from a visor older
	// than this field; farEnd() falls back to the dialed orientation.
	FarEndPK      string `json:"far_end_pk,omitempty"`
	MuxEnabled    bool   `json:"mux_enabled"`
	SACKEnabled   bool   `json:"sack_enabled"`
	PerFrameNoise bool   `json:"per_frame_noise"`
	// Directional/Flipped describe the unidirectional-mux state (CapUniDir): each
	// direction rides a disjoint leg CLASS, and Flipped tells which class carries
	// which direction. Absent before now, so "is this group directional" was
	// invisible from the CLI.
	Directional bool `json:"directional,omitempty"`
	Flipped     bool `json:"flipped,omitempty"`
	// FlipPinned is the operator's manual direction pin: "auto" (flip controller
	// in charge), "default" or "flipped" (mapping held by 'proxy mux direction',
	// controller dormant). Empty on a non-directional mux.
	FlipPinned      string       `json:"flip_pinned,omitempty"`
	Distribution    string       `json:"distribution,omitempty"`
	ReorderPending  int          `json:"reorder_pending,omitempty"`
	ReorderGapAgeMS float64      `json:"reorder_gap_age_ms,omitempty"`
	WriteSeq        uint32       `json:"write_seq,omitempty"`
	FECEnabled      bool         `json:"fec_enabled,omitempty"`
	FECReconstructs uint64       `json:"fec_reconstructs,omitempty"`
	Legs            []muxLegInfo `json:"legs"`
	// Recovery is the loss-recovery view — the sender's retransmit machinery
	// next to the receiver's reorder frontier. Mirrored here (and rendered as
	// one text line) because BOTH output paths round-trip through this struct,
	// so a field the visor sends but this mirror lacks is silently dropped.
	Recovery *muxRecoveryInfo `json:"recovery,omitempty"`
	// TunnelRole is the local end's label for this route group: "active" (it
	// carries streams) or "standby" (held open and measured, ready to take
	// over). Empty for a group that is not one of a multi-tunnel app's
	// tunnels, and empty when read from the EXIT — the accepting end does not
	// know which of a peer's tunnels are in standby.
	TunnelRole string `json:"tunnel_role,omitempty"`
	// LegReserve marks a standby group a leg split built: a leg the pool can
	// re-take, never a tunnel.
	LegReserve bool `json:"leg_reserve,omitempty"`
	// Shape / ShapeTarget / ShapeSource are the SESSION's multiplexing shape:
	// what this app holds to this exit right now ("2x2" = two tunnels of two
	// legs), the shape it is being held at, and whether that target came from
	// the auto rule or from the mux.shape knob. Empty on a standby tunnel and
	// on an accept-side group.
	Shape       string `json:"shape,omitempty"`
	ShapeTarget string `json:"shape_target,omitempty"`
	ShapeSource string `json:"shape_source,omitempty"`
	// ShapeTunnels is the k the target asks for (0 under auto). LastMove is the
	// session's most recent shape move and MoveCounts the tally per move name,
	// so `mux info` shows WHY the shape is what it is without the event ring.
	ShapeTunnels int               `json:"shape_tunnels,omitempty"`
	LastMove     *muxShapeMoveInfo `json:"last_move,omitempty"`
	MoveCounts   map[string]uint64 `json:"move_counts,omitempty"`
}

// muxShapeMoveInfo is the CLI-side mirror of router.MuxShapeMove (json tags are
// the stable contract): one of the four shape primitives, the shapes either
// side of it, and the sentence that explains it.
type muxShapeMoveInfo struct {
	Move   string    `json:"move"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// muxRecoveryInfo is the CLI-side mirror of router.MuxRecovery (json tags are
// the stable contract). A reorder wedge is diagnosed by reading the sender half
// against the receiver half: SACKsRecv flat with LastSACKRecvMsAgo growing means
// the peer's feedback is not arriving; RetxSkippedMissing climbing means it IS
// arriving but names sequences the retx buffer no longer holds.
type muxRecoveryInfo struct {
	WriteSeq           uint32  `json:"write_seq"`
	RetxHeld           int     `json:"retx_held"`
	RetxMinSeq         uint32  `json:"retx_min_seq"`
	RetxMaxSeq         uint32  `json:"retx_max_seq"`
	RetxSent           uint64  `json:"retx_sent"`
	RetxSkippedMissing uint64  `json:"retx_skipped_missing"`
	RetxReqSACK        uint64  `json:"retx_req_sack"`
	RetxReqHOL         uint64  `json:"retx_req_hol"`
	RetxReqFlush       uint64  `json:"retx_req_flush"`
	RetxSendErrors     uint64  `json:"retx_send_errors"`
	SendWindowWaits    uint64  `json:"send_window_waits"`
	SendWindowTimeouts uint64  `json:"send_window_timeouts"`
	TLPProbes          uint64  `json:"tlp_probes"`
	SACKsRecv          uint64  `json:"sacks_recv"`
	LastSACKRecvMsAgo  float64 `json:"last_sack_recv_ms_ago"`
	LastSACKRecvContig uint32  `json:"last_sack_recv_contig"`
	ReorderNextSeq     uint32  `json:"reorder_next_seq"`
	ReorderPending     int     `json:"reorder_pending"`
	ReorderDrops       uint64  `json:"reorder_drops"`
	GapAgeMS           float64 `json:"gap_age_ms"`
	SACKsSent          uint64  `json:"sacks_sent"`
	SACKSendErrors     uint64  `json:"sack_send_errors"`
	LastSACKSentMsAgo  float64 `json:"last_sack_sent_ms_ago"`
	WedgeTicks         int64   `json:"wedge_ticks"`
	Wedges             uint64  `json:"wedges"`
	LongestWedgeMS     int64   `json:"longest_wedge_ms"`
}

type muxLegInfo struct {
	Index          int     `json:"index"`
	TransportID    string  `json:"transport_id"`
	TpType         string  `json:"tp_type"`
	RemotePK       string  `json:"remote_pk"`
	LatencyMS      float64 `json:"latency_ms,omitempty"`
	RouteLatencyMS float64 `json:"route_latency_ms,omitempty"`
	// Direct is true for a 1-hop leg straight to the far endpoint, false for a
	// relayed (multihop) leg. The router computes it, but the CLI mirror struct
	// dropped it — so it read as null in `proxy mux-info --json` even though the
	// unidirectional split keys on exactly this.
	Direct      bool   `json:"direct"`
	SentBytes   uint64 `json:"sent_bytes"`
	SentPackets uint64 `json:"sent_packets"`
	RecvBytes   uint64 `json:"recv_bytes"`
	RecvPackets uint64 `json:"recv_packets"`
	// PayloadBytes is the unique in-order payload this leg delivered (retransmits
	// excluded), so per-leg values sum to the transfer size — the clean signal for
	// which legs carried a direction's data.
	PayloadBytes uint64 `json:"payload_bytes"`
	// DupBytes / RepairBytes decompose RecvBytes further: inbound duplicates
	// (the peer's spurious retransmits, concentrated on the fastest leg) and
	// FEC repair frames (deliberate overhead).
	DupBytes       uint64  `json:"dup_bytes"`
	RepairBytes    uint64  `json:"repair_bytes"`
	Retransmits    uint64  `json:"retransmits"`
	GoodputBps     float64 `json:"goodput_bps,omitempty"`
	GoodputUpBps   float64 `json:"goodput_up_bps,omitempty"`
	GoodputDownBps float64 `json:"goodput_down_bps,omitempty"`
	Alive          bool    `json:"alive"`
	Standby        bool    `json:"standby"`
	// Hops is the leg's full forward route (every hop to the destination,
	// full PKs, per-hop transport type + latency) — the visor has sent it
	// since the per-leg route telemetry landed, but this mirror struct
	// lacked the field, so BOTH output paths (which round-trip the RPC
	// response through this struct — see render) silently dropped it:
	// `--json`/`--jq` showed every leg with an empty hop list while
	// `proxy tree` (whose own treeLegInfo mirror carries the field)
	// rendered the full chains from the very same RPC.
	Hops []muxHopInfo `json:"hops,omitempty"`
}

// muxHopInfo is one hop of a leg's forward route — the CLI-side mirror of
// visor.MuxHopInfo (json tags are the stable contract). From/To are FULL
// public keys, never truncated.
type muxHopInfo struct {
	TpID      string  `json:"tp_id"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	TpType    string  `json:"tp_type"`
	LatencyMS float64 `json:"latency_ms,omitempty"`
}

// muxRateTracker remembers the previous poll's per-leg byte counters so
// --watch can render throughput (rate), each leg's share of the total, and an
// aggregate — the live "what am I getting" view — instead of just cumulative
// counters. Keyed by route-group descriptor + leg index (both stable across
// polls). A one-shot render uses a fresh tracker, so rates show "-".
type muxRateTracker struct {
	prev map[string]muxLegBytes
	at   time.Time
}

type muxLegBytes struct{ sent, recv uint64 }

func newMuxRateTracker() *muxRateTracker { return &muxRateTracker{prev: map[string]muxLegBytes{}} }

// msAgo renders a "milliseconds since" age from the recovery view. The wire
// carries -1 for "never", which must not read as "just now".
func msAgo(ms float64) string {
	if ms < 0 {
		return "(never)"
	}
	if ms < 1000 {
		return fmt.Sprintf("%.0fms ago", ms)
	}
	return fmt.Sprintf("%.1fs ago", ms/1000)
}

// humanRate renders a bytes/sec rate (0 or negative → "0B/s").
func humanRate(bytesPerSec float64) string {
	if bytesPerSec <= 0 {
		return "0B/s"
	}
	return humanBytes(uint64(bytesPerSec)) + "/s"
}

// renderMuxInfo prints the visor's mux info response. We re-marshal/
// unmarshal through the local muxRouteGroupInfo struct so the CLI's
// render logic doesn't reach into the visor package's internal type
// — the JSON contract is the stable boundary.
//
// infos is the value returned by rpcClient.RouteGroupMuxInfo; we
// take it as 'any' so the CLI doesn't import the visor type
// directly.
func (t *muxRateTracker) render(cmd *cobra.Command, infos any) {
	// JSON path: marshal the wire response directly. Re-encoding via
	// our local mirror struct preserves field naming and avoids
	// importing the visor type for json contract reasons.
	if cliout.JSONMode(cmd) {
		raw, _ := json.Marshal(infos) //nolint:errcheck
		var roundTripped []muxRouteGroupInfo
		_ = json.Unmarshal(raw, &roundTripped) //nolint:errcheck
		internal.Catch(cmd.Flags(), cliout.Print(cmd, roundTripped))
		return
	}

	// Re-marshal for the text path's data shape too — same JSON
	// contract end-to-end so add-fields-on-server-only never silently
	// drops out of the CLI render.
	raw, _ := json.Marshal(infos) //nolint:errcheck
	var rgs []muxRouteGroupInfo
	_ = json.Unmarshal(raw, &rgs) //nolint:errcheck

	if len(rgs) == 0 {
		cmdutil.Printf("no active route groups for app=%s\n", muxInfoApp)
		return
	}

	// Throughput is a rate, so it needs two samples. On the first render (or a
	// one-shot) t.at is zero — rates / share / aggregate show "-"; --watch
	// fills them in from the second tick onward.
	now := time.Now()
	elapsed := now.Sub(t.at).Seconds()
	haveRates := !t.at.IsZero() && elapsed > 0
	next := make(map[string]muxLegBytes)

	for ri, rg := range rgs {
		// role=standby marks a tunnel held open, measured and ready to take
		// over but carrying no streams. Printed only when the local end
		// labeled the group; an exit never does.
		role := ""
		if rg.TunnelRole != "" {
			role = "  role=" + rg.TunnelRole
			if rg.LegReserve {
				role += "(leg reserve)"
			}
		}
		// The session's shape, printed on the tunnel it was measured from:
		// what this app holds to this exit, and what it is aimed at.
		if rg.Shape != "" {
			role += "  shape=" + rg.Shape
			if rg.ShapeTarget != "" && rg.ShapeTarget != rg.Shape {
				role += "->" + rg.ShapeTarget
			}
			if rg.ShapeSource != "" {
				role += "(" + rg.ShapeSource + ")"
			}
		}
		if rg.LastMove != nil {
			role += "  last=" + rg.LastMove.Move
		}
		if n := rg.MoveCounts; len(n) > 0 {
			keys := make([]string, 0, len(n))
			for k := range n {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s=%d", k, n[k]))
			}
			role += "  moves[" + strings.Join(parts, " ") + "]"
		}
		cmdutil.Printf("rg[%d] %s:%d → %s:%d  mux=%v sack=%v perframe=%v  legs=%d%s\n",
			ri,
			rg.Desc.SrcPK, rg.Desc.SrcPort,
			rg.Desc.DstPK, rg.Desc.DstPort,
			rg.MuxEnabled, rg.SACKEnabled, rg.PerFrameNoise, len(rg.Legs), role)
		if rg.MuxEnabled {
			// dist + reorder frontier: a rising pending with a growing gap age is
			// the head-of-line-blocking stall signal for a black-holing leg.
			gap := "0"
			if rg.ReorderGapAgeMS > 0 {
				gap = fmt.Sprintf("%.0fms", rg.ReorderGapAgeMS)
			}
			cmdutil.Printf("       dist=%s  reorder_pending=%d  gap_age=%s  write_seq=%d\n",
				rg.Distribution, rg.ReorderPending, gap, rg.WriteSeq)
			// Directional groups: which class carries which direction, and whether
			// an operator pin ('proxy mux direction') holds the mapping.
			if rg.Directional {
				cmdutil.Printf("       directional=true  flipped=%v  flip_pinned=%s\n",
					rg.Flipped, rg.FlipPinned)
			}
			// Loss recovery, one line: the sender's retransmit window and the
			// inbound SACK feedback, then the receive frontier's wedge history.
			// A stalled group witherr=%d window_waits=%d/%d tlp=%d | sack_recv going stale is a dead feedback path;
			// one with retx_skip climbing is a retx window that aged out.
			if r := rg.Recovery; r != nil {
				cmdutil.Printf("       recovery: retx_held=%d[%d..%d] sent=%d skip_missing=%d req[sack=%d hol=%d flush=%d] err=%d window_waits=%d/%d tlp=%d | sack_recv| sack_recv=%d %s contig=%d | sack_sent=%d %s | reorder_drops=%d wedge_ticks=%d wedges=%d longest=%dms\n",
					r.RetxHeld, r.RetxMinSeq, r.RetxMaxSeq, r.RetxSent, r.RetxSkippedMissing, r.RetxReqSACK, r.RetxReqHOL, r.RetxReqFlush, r.RetxSendErrors, r.SendWindowWaits, r.SendWindowTimeouts, r.TLPProbes,
					r.SACKsRecv, msAgo(r.LastSACKRecvMsAgo), r.LastSACKRecvContig,
					r.SACKsSent, msAgo(r.LastSACKSentMsAgo),
					r.ReorderDrops, r.WedgeTicks, r.Wedges, r.LongestWedgeMS)
			}
		}

		// Sort legs by index so the row order is stable across snapshots.
		slices.SortStableFunc(rg.Legs, func(a, b muxLegInfo) int {
			return cmp.Compare(a.Index, b.Index)
		})

		// rg descriptor is the stable cross-poll key (the list index can shift).
		rgKey := fmt.Sprintf("%s:%d>%s:%d", rg.Desc.SrcPK, rg.Desc.SrcPort, rg.Desc.DstPK, rg.Desc.DstPort)

		// Pass 1: per-leg recv/sent rate from the byte delta since last poll,
		// plus the rg totals (for the aggregate line + each leg's share).
		recvRate := make([]float64, len(rg.Legs))
		sentRate := make([]float64, len(rg.Legs))
		var totRecv, totSent float64
		for li, leg := range rg.Legs {
			key := fmt.Sprintf("%s#%d", rgKey, leg.Index)
			if haveRates {
				if p, ok := t.prev[key]; ok {
					if leg.RecvBytes >= p.recv { // guard counter reset (rg recreated)
						recvRate[li] = float64(leg.RecvBytes-p.recv) / elapsed
					}
					if leg.SentBytes >= p.sent {
						sentRate[li] = float64(leg.SentBytes-p.sent) / elapsed
					}
				}
			}
			next[key] = muxLegBytes{sent: leg.SentBytes, recv: leg.RecvBytes}
			totRecv += recvRate[li]
			totSent += sentRate[li]
		}

		// Pass 2: render. recv/s, sent/s, share, health are the live signals;
		// recv/sent are the cumulative totals. share surfaces the self-healing
		// story — one leg at ~100% means the others are degraded/dropped.
		var b bytes.Buffer
		w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
		fmt.Fprintln(w, "  leg\ttp_id\ttype\tremote\tlatency\trecv/s\tsent/s\tshare\thealth\trecv\tsent") //nolint:errcheck
		active := 0
		for li, leg := range rg.Legs {
			lat := "-"
			if leg.LatencyMS > 0 {
				lat = fmt.Sprintf("%.0fms", leg.LatencyMS)
			}
			rrate, srate, share := "-", "-", "-"
			if haveRates {
				rrate, srate = humanRate(recvRate[li]), humanRate(sentRate[li])
				share = "0%"
				if totRecv > 0 {
					share = fmt.Sprintf("%.0f%%", recvRate[li]/totRecv*100)
				}
			}
			health := "idle"
			if recvRate[li] > 0 || sentRate[li] > 0 {
				health, active = "active", active+1
			}
			fmt.Fprintf(w, "  %d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", //nolint:errcheck
				leg.Index,
				shortTpID(leg.TransportID),
				leg.TpType,
				leg.RemotePK,
				lat, rrate, srate, share, health,
				humanBytes(leg.RecvBytes), humanBytes(leg.SentBytes),
			)
		}
		w.Flush() //nolint:errcheck,gosec
		cmdutil.Print(b.String())
		if haveRates {
			cmdutil.Printf("  total  recv/s=%s  sent/s=%s  (%d/%d legs active)\n",
				humanRate(totRecv), humanRate(totSent), active, len(rg.Legs))
		}
		if ri < len(rgs)-1 {
			cmdutil.Println()
		}
	}

	t.prev = next
	t.at = now
}

func shortTpID(id string) string {
	if muxInfoVerbose || len(id) <= 12 {
		return id
	}
	return id[:8] + "…"
}

func humanBytes(n uint64) string {
	const (
		k = 1024
		m = k * 1024
		g = m * 1024
	)
	switch {
	case n >= g:
		return fmt.Sprintf("%.1fG", float64(n)/float64(g))
	case n >= m:
		return fmt.Sprintf("%.1fM", float64(n)/float64(m))
	case n >= k:
		return fmt.Sprintf("%.1fK", float64(n)/float64(k))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

// farEnd is this route group's PEER — the exit for a dialing client. The visor
// names it outright (far_end_pk) because the setup node hands EACH edge the
// descriptor that points AT that edge: Desc.DstPK is the LOCAL visor on both
// sides, so rendering it as the route's destination printed this visor's own
// key as its exit. A visor older than the field sends nothing (or a null key),
// and the dialed orientation — the descriptor's Src — is the answer then.
func (rg muxRouteGroupInfo) farEnd() string {
	if pk := rg.FarEndPK; pk != "" && strings.Trim(pk, "0") != "" {
		return pk
	}
	return rg.Desc.SrcPK
}
