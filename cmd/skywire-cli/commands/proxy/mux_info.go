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
		link, err := clirpc.ReconnectorOpen(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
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

		// Watch mode redraws like top. One tracker lives across ticks to derive per-leg rates.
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

// muxCountersInfo mirrors router.MuxCounters' JSON, the mux_counters of `visor state
// --select mux`.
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

// muxCountersFrom decodes mux_counters from a *visor.StateSnapshot, taken as any to avoid
// the import. It returns nil if absent.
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

// printMuxCounters prints the router counters on one line. It prints nothing in --json mode,
// which must stay one document for bench/*.sh, or when mc is nil.
func printMuxCounters(cmd *cobra.Command, mc *muxCountersInfo) {
	if mc == nil || cliout.JSONMode(cmd) {
		return
	}
	cmdutil.Printf("counters: promotions=%d  rehome sent/recv/acked/failed=%d/%d/%d/%d  split sent/recv/acked/failed=%d/%d/%d/%d  fanout engage/release=%d/%d  integrity aead/delivery-crc=%d/%d\n",
		mc.TunnelPromotions, mc.LegRehomesSent, mc.LegRehomesReceived, mc.LegRehomesAcked, mc.LegRehomesFailed,
		mc.LegSplitsSent, mc.LegSplitsReceived, mc.LegSplitsAcked, mc.LegSplitsFailed,
		mc.ForwardFanoutEngaged, mc.ForwardFanoutReleased, mc.AEADFailures, mc.DeliveryCRCFailures)
}

// muxRouteGroupInfo mirrors visor.MuxRouteGroupInfo, with the JSON tags as the contract.
type muxRouteGroupInfo struct {
	Desc struct {
		DstPK   string `json:"dst_pk"`
		SrcPK   string `json:"src_pk"`
		DstPort int    `json:"dst_port"`
		SrcPort int    `json:"src_port"`
	} `json:"desc"`
	// FarEndPK is the peer this group reaches. Desc.DstPK is the local visor on both sides, and
	// farEnd() covers older visors that send no FarEndPK.
	FarEndPK      string `json:"far_end_pk,omitempty"`
	MuxEnabled    bool   `json:"mux_enabled"`
	SACKEnabled   bool   `json:"sack_enabled"`
	PerFrameNoise bool   `json:"per_frame_noise"`
	// Directional and Flipped describe unidirectional mux (CapUniDir), where each direction has
	// its own leg class and Flipped says which.
	Directional bool `json:"directional,omitempty"`
	Flipped     bool `json:"flipped,omitempty"`
	// FlipPinned is "auto", "default" or "flipped" from `proxy mux direction`, empty if the mux
	// is not directional.
	FlipPinned      string       `json:"flip_pinned,omitempty"`
	Distribution    string       `json:"distribution,omitempty"`
	ReorderPending  int          `json:"reorder_pending,omitempty"`
	ReorderGapAgeMS float64      `json:"reorder_gap_age_ms,omitempty"`
	WriteSeq        uint32       `json:"write_seq,omitempty"`
	FECEnabled      bool         `json:"fec_enabled,omitempty"`
	FECReconstructs uint64       `json:"fec_reconstructs,omitempty"`
	Legs            []muxLegInfo `json:"legs"`
	// Recovery is the loss recovery view. A field missing from this mirror is silently dropped
	// from both outputs.
	Recovery *muxRecoveryInfo `json:"recovery,omitempty"`
	// TunnelRole is "active" or "standby" for a multi-tunnel app's group. It is empty otherwise
	// and when read from the exit.
	TunnelRole string `json:"tunnel_role,omitempty"`
	// LegReserve marks a standby group a leg split built: a leg the pool can
	// re-take, never a tunnel.
	LegReserve bool `json:"leg_reserve,omitempty"`
	// Shape, ShapeTarget and ShapeSource are the session's mux shape ("2x2"), its target and
	// whether auto or mux.shape set it. Empty on standby and accept groups.
	Shape       string `json:"shape,omitempty"`
	ShapeTarget string `json:"shape_target,omitempty"`
	ShapeSource string `json:"shape_source,omitempty"`
	// ShapeTunnels is the target's k, 0 under auto. LastMove and MoveCounts explain the shape.
	ShapeTunnels int               `json:"shape_tunnels,omitempty"`
	LastMove     *muxShapeMoveInfo `json:"last_move,omitempty"`
	MoveCounts   map[string]uint64 `json:"move_counts,omitempty"`
}

// muxShapeMoveInfo mirrors router.MuxShapeMove, one shape primitive with the shapes before
// and after and a reason.
type muxShapeMoveInfo struct {
	Move   string    `json:"move"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// muxRecoveryInfo mirrors router.MuxRecovery. Flat SACKsRecv means feedback is lost, and
// rising RetxSkippedMissing means it names sequences no longer buffered.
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
	// Direct is true for a 1-hop leg and false for a relayed one. The unidirectional split uses
	// it.
	Direct      bool   `json:"direct"`
	SentBytes   uint64 `json:"sent_bytes"`
	SentPackets uint64 `json:"sent_packets"`
	RecvBytes   uint64 `json:"recv_bytes"`
	RecvPackets uint64 `json:"recv_packets"`
	// PayloadBytes is unique in-order payload this leg delivered, without retransmits, so legs
	// sum to the transfer size.
	PayloadBytes uint64 `json:"payload_bytes"`
	// DupBytes and RepairBytes split RecvBytes into inbound duplicates and FEC repair frames.
	DupBytes       uint64  `json:"dup_bytes"`
	RepairBytes    uint64  `json:"repair_bytes"`
	Retransmits    uint64  `json:"retransmits"`
	GoodputBps     float64 `json:"goodput_bps,omitempty"`
	GoodputUpBps   float64 `json:"goodput_up_bps,omitempty"`
	GoodputDownBps float64 `json:"goodput_down_bps,omitempty"`
	Alive          bool    `json:"alive"`
	Standby        bool    `json:"standby"`
	// Hops is the leg's full forward route. It must be in this mirror or both outputs drop it.
	Hops []muxHopInfo `json:"hops,omitempty"`
}

// muxHopInfo mirrors visor.MuxHopInfo, one hop of a leg. From and To are full public keys.
type muxHopInfo struct {
	TpID      string  `json:"tp_id"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	TpType    string  `json:"tp_type"`
	LatencyMS float64 `json:"latency_ms,omitempty"`
}

// muxRateTracker keeps the last poll's per-leg counters, keyed by descriptor and leg index,
// so --watch can show rates. A one-shot render shows "-".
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

// renderMuxInfo prints the mux info. infos is any and is re-marshaled through the local
// mirror, so the CLI does not import the visor type.
func (t *muxRateTracker) render(cmd *cobra.Command, infos any) {
	// Marshal through the local mirror, which keeps field names without importing the visor
	// type.
	if cliout.JSONMode(cmd) {
		raw, _ := json.Marshal(infos) //nolint:errcheck
		var roundTripped []muxRouteGroupInfo
		_ = json.Unmarshal(raw, &roundTripped) //nolint:errcheck
		internal.Catch(cmd.Flags(), cliout.Print(cmd, roundTripped))
		return
	}

	// The text path also goes through the JSON contract.
	raw, _ := json.Marshal(infos) //nolint:errcheck
	var rgs []muxRouteGroupInfo
	_ = json.Unmarshal(raw, &rgs) //nolint:errcheck

	if len(rgs) == 0 {
		cmdutil.Printf("no active route groups for app=%s\n", muxInfoApp)
		return
	}

	// Rates need two samples, so the first render shows "-".
	now := time.Now()
	elapsed := now.Sub(t.at).Seconds()
	haveRates := !t.at.IsZero() && elapsed > 0
	next := make(map[string]muxLegBytes)

	for ri, rg := range rgs {
		// role=standby marks a ready tunnel with no streams. An exit never labels one.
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
			// One recovery line. Stale sack_recv means a dead feedback path, and rising retx_skip means
			// an aged-out retx window.
			if r := rg.Recovery; r != nil {
				cmdutil.Printf("       recovery: retx_held=%d[%d..%d] sent=%d skip_missing=%d req[sack=%d hol=%d flush=%d] err=%d window_waits=%d/%d tlp=%d | sack_recv=%d %s contig=%d | sack_sent=%d %s | reorder_drops=%d wedge_ticks=%d wedges=%d longest=%dms\n",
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

		// Pass 2 renders. A share of about 100% on one leg means the others are degraded or dropped.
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

// farEnd is this group's peer, from far_end_pk, since Desc.DstPK is the local visor on both
// sides. Older visors lack it, so it falls back to Desc's Src.
func (rg muxRouteGroupInfo) farEnd() string {
	if pk := rg.FarEndPK; pk != "" && strings.Trim(pk, "0") != "" {
		return pk
	}
	return rg.Desc.SrcPK
}
