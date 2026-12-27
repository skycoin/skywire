// Package ping cmd/skywire-cli/commands/visor/ping/mux_bandwidth.go c4-vis-cli
//
// CLI consumer of the StreamMuxBandwidth RPC for `visor ping mux-bw`, with human output
// or NDJSON (--json, --output).
package ping

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
)

var (
	muxBwRoutes         int
	muxBwDuration       time.Duration
	muxBwPacketSizeKb   int
	muxBwMinHops        int
	muxBwSetupTimeout   time.Duration
	muxBwProbeRTT       bool
	muxBwProbeInterval  time.Duration
	muxBwSampleInterval time.Duration
	muxBwLocalRoute     bool
	muxBwIdleBaseline   time.Duration
	muxBwJSON           bool
	muxBwQuiet          bool
	muxBwOutFile        string
	muxBwRoutingPolicy  string
	muxBwPolicyApp      string
)

// addMuxBwCommonFlags registers the flag set shared by `mux-bw` and its
// policy-driven sibling `policy-bw`, so the two commands stay in lockstep.
func addMuxBwCommonFlags(cmd *cobra.Command) {
	cmd.Flags().IntVarP(&muxBwRoutes, "routes", "r", 1,
		"number of parallel route connections (1 = baseline single route)")
	cmd.Flags().DurationVarP(&muxBwDuration, "duration", "d", 30*time.Second,
		"how long to pump bytes (excludes route-setup time)")
	cmd.Flags().IntVarP(&muxBwPacketSizeKb, "size", "s", 32,
		"per-write block size in KB")
	cmd.Flags().IntVar(&muxBwMinHops, "min-hops", 0,
		"route-finder min hops constraint (>=2 excludes the direct transport)")
	cmd.Flags().DurationVar(&muxBwSetupTimeout, "setup-timeout", 30*time.Second,
		"per-route setup timeout")
	cmd.Flags().BoolVar(&muxBwProbeRTT, "probe-rtt", false,
		"also send small-packet RTT probes during the load (queueing-delay measurement)")
	cmd.Flags().DurationVar(&muxBwProbeInterval, "probe-interval", 100*time.Millisecond,
		"interval between RTT probes when --probe-rtt is set")
	cmd.Flags().DurationVar(&muxBwSampleInterval, "sample-interval", 1*time.Second,
		"interval between MuxBandwidthSample events")
	cmd.Flags().BoolVar(&muxBwLocalRoute, "local-route", false,
		"use locally-cached TPD data for route calculation (faster setup; may be stale)")
	cmd.Flags().DurationVar(&muxBwIdleBaseline, "idle-baseline", 0,
		"run an idle RTT-probe phase of this duration BEFORE the bulk pump; the summary then prints queueing delay = loaded_pXX - idle_pXX (implies --probe-rtt)")
	cmd.Flags().BoolVarP(&muxBwQuiet, "quiet", "q", false,
		"in human mode: suppress per-event rows; print only setup + summary")
	cmd.Flags().StringVarP(&muxBwOutFile, "output", "O", "",
		"append NDJSON of every event to FILE (independent of stdout mode)")
}

func init() {
	addMuxBwCommonFlags(muxBandwidthCmd)
	RootCmd.AddCommand(muxBandwidthCmd)

	addMuxBwCommonFlags(policyBandwidthCmd)
	policyBandwidthCmd.Flags().StringVar(&muxBwRoutingPolicy, "routing-policy", "",
		"routing-policy engine driving the run: preset:<name> (rotating-bw, latency-adaptive, elastic-mux, adaptive, probe-and-prune, app-mux), @/path/to.wasm, @/path/to.star, or inline Starlark (REQUIRED)")
	policyBandwidthCmd.Flags().StringVar(&muxBwPolicyApp, "policy-app", "skysocks-client",
		"app name the policy engine sees (RoutingContext.App); presets branch on it")
	_ = policyBandwidthCmd.MarkFlagRequired("routing-policy") //nolint:errcheck
	RootCmd.AddCommand(policyBandwidthCmd)
}

var muxBandwidthCmd = &cobra.Command{
	Use:   "mux-bw <pk>",
	Short: "Multiplexed-route bandwidth + queueing-delay probe (human output by default; --json for NDJSON)",
	Long: `Pump bytes from this visor to a peer visor across N parallel
routes, optionally probing RTT during the load to capture queueing
delay.

Default output: human-readable per-second sample rows + a final
summary with per-route setup times, totals, peak rates, the loaded
RTT distribution (when --probe-rtt is set), and the termination
reason. The queueing-delay measurement reads off that summary
without piping through jq.

--json: NDJSON envelope per event, same shape as tree-stream:
  {"ts":"<RFC3339Nano>","type":"route_established|sample|rtt_probe|done|error","data":{...}}

--output FILE: tee NDJSON to FILE regardless of stdout mode.

Run shapes:

  --routes 1                        # single route, route-finder picks freely
  --routes 1 --min-hops 2           # single non-direct path
  --routes N --min-hops 2           # N parallel routes excluding direct

Pair with --probe-rtt to capture loaded-RTT samples concurrent
with the bulk pump. The loaded RTT minus the unloaded baseline IS
the queueing delay.

Examples:

  # Baseline single direct route, 30s, with RTT probing:
  skywire cli visor ping mux-bw <peer-pk> --probe-rtt

  # Mux 4 routes excluding direct, 60s, with RTT probing:
  skywire cli visor ping mux-bw <peer-pk> --routes 4 --min-hops 2 --duration 60s --probe-rtt

  # Same run but capture NDJSON for offline analysis:
  skywire cli visor ping mux-bw <peer-pk> --routes 4 --output /tmp/mux.ndjson`,
	Args: cobra.ExactArgs(1),
	Run:  runMuxBandwidth,
}

// policyBandwidthCmd is mux-bw with a routing policy choosing and adapting the legs. It
// is separate so mux-bw stays a policy-free baseline.
var policyBandwidthCmd = &cobra.Command{
	Use:   "policy-bw <pk>",
	Short: "Policy-driven multiplexed-route bandwidth rig — proves a routing-policy preset is adaptive over a live mux",
	Long: `Pump bytes across a multiplexed route to a peer visor, with the mux
leg set DRIVEN BY A ROUTING-POLICY ENGINE instead of a fixed plan.

Unlike mux-bw (which dials N disjoint routes and pumps them unchanged),
policy-bw:

  * calls the policy's decide_route hook at setup to pick the mux leg
    count + min-hops; and
  * fires the policy's on_tick hook on the preset's rotation cadence,
    applying the returned leg actions live — dropping a slow leg, adding
    a fresh disjoint one, or promoting/demoting warm standbys.

Every leg-set mutation is emitted as a leg_lifecycle event (and each
leg's warm-standby gate_state + EWMA latency ride the per-leg samples),
so an NDJSON capture shows the preset adapting over time.

Output shapes match mux-bw exactly (human rows + summary by default,
--json for NDJSON, --output to tee). --routing-policy is REQUIRED.

Examples:

  # Latency-adaptive over a 5-wide multi-hop mux for 5 minutes, NDJSON:
  skywire cli visor ping policy-bw <peer-pk> --routing-policy preset:latency-adaptive \
      --routes 5 --min-hops 2 --duration 5m -O /tmp/policy.ndjson

  # Rotating-bw (privacy) preset, watching the warm-standby hot-swaps:
  skywire cli visor ping policy-bw <peer-pk> --routing-policy preset:rotating-bw \
      --min-hops 2 --duration 5m --json`,
	Args: cobra.ExactArgs(1),
	Run:  runMuxBandwidth,
}

func runMuxBandwidth(cmd *cobra.Command, args []string) {
	// Use the persistent --json. NDJSON is this command's machine output because the run is
	// long and callers want it live.
	muxBwJSON = cliout.JSONMode(cmd)
	targetPK := args[0]

	ctx, cancel := muxBwSignalContext()
	defer cancel()

	client, err := rpcgrpc.NewPingClient(clirpc.AddrOfRun())
	if err != nil {
		cmdutil.Eprintf("mux-bw: gRPC client connect: %v\n", err)
		cmdutil.Exit(1)
	}
	defer client.Close() //nolint:errcheck

	req := &rpcgrpc.MuxBandwidthRequest{
		TargetPk:               targetPK,
		Routes:                 int32(muxBwRoutes), //nolint:gosec
		DurationNs:             muxBwDuration.Nanoseconds(),
		PacketSizeKb:           int32(muxBwPacketSizeKb), //nolint:gosec
		MinHops:                int32(muxBwMinHops),      //nolint:gosec
		SetupTimeoutNs:         muxBwSetupTimeout.Nanoseconds(),
		ProbeRtt:               muxBwProbeRTT || muxBwIdleBaseline > 0,
		ProbeIntervalNs:        muxBwProbeInterval.Nanoseconds(),
		SampleIntervalNs:       muxBwSampleInterval.Nanoseconds(),
		LocalRoute:             muxBwLocalRoute,
		IdleBaselineDurationNs: muxBwIdleBaseline.Nanoseconds(),
		RoutingPolicy:          muxBwRoutingPolicy,
		PolicyApp:              muxBwPolicyApp,
	}

	stream, err := client.StreamMuxBandwidth(ctx, req)
	if err != nil {
		cmdutil.Eprintf("mux-bw: StreamMuxBandwidth call: %v\n", err)
		cmdutil.Exit(1)
	}

	stdoutEnc := json.NewEncoder(cmdutil.Stdout())
	marshaler := protojson.MarshalOptions{
		UseProtoNames:   true,
		EmitUnpopulated: false,
	}

	var fileEnc *json.Encoder
	if muxBwOutFile != "" {
		f, fErr := os.OpenFile(muxBwOutFile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0644) //nolint:gosec
		if fErr != nil {
			cmdutil.Eprintf("mux-bw: open --output file: %v\n", fErr)
			cmdutil.Exit(1)
		}
		defer f.Close() //nolint:errcheck
		fileEnc = json.NewEncoder(f)
	}

	tracker := newMuxBwTracker()
	startedAt := time.Now()

	if !muxBwJSON && !muxBwQuiet {
		cmdutil.Eprintln(muxBwHumanHeader(targetPK, req))
	}

	for {
		ev, recvErr := stream.Recv()
		if recvErr != nil {
			if streamClosed(recvErr) {
				break
			}
			cmdutil.Eprintf("mux-bw: stream recv: %v\n", recvErr)
			cmdutil.Exit(1)
		}

		tracker.record(ev)

		if fileEnc != nil {
			if err := emitMuxBwOne(fileEnc, marshaler, ev); err != nil {
				cmdutil.Eprintf("mux-bw: emit to file: %v\n", err)
				cmdutil.Exit(1)
			}
		}

		switch {
		case muxBwJSON:
			if err := emitMuxBwOne(stdoutEnc, marshaler, ev); err != nil {
				cmdutil.Eprintf("mux-bw: emit: %v\n", err)
				cmdutil.Exit(1)
			}
		case muxBwQuiet:
			// Suppress per-event rows.
		default:
			muxBwEmitHumanRow(cmdutil.Stdout(), ev, startedAt)
		}
	}

	if !muxBwJSON {
		tracker.printSummary(cmdutil.Stdout())
	}
	if ctx.Err() == nil && tracker.failed() {
		cmdutil.Exit(1)
	}
}

// Human output

func muxBwHumanHeader(targetPK string, req *rpcgrpc.MuxBandwidthRequest) string {
	parts := []string{
		fmt.Sprintf("routes=%d", req.Routes),
		fmt.Sprintf("duration=%s", time.Duration(req.DurationNs)),
	}
	if req.MinHops > 0 {
		parts = append(parts, fmt.Sprintf("min-hops=%d", req.MinHops))
	}
	if req.ProbeRtt {
		parts = append(parts, "probe-rtt")
	}
	if req.IdleBaselineDurationNs > 0 {
		parts = append(parts, fmt.Sprintf("idle-baseline=%s", time.Duration(req.IdleBaselineDurationNs)))
	}
	return fmt.Sprintf("mux-bw → %s  %s", targetPK, strings.Join(parts, " "))
}

func muxBwEmitHumanRow(w io.Writer, ev *rpcgrpc.MuxBandwidthEvent, start time.Time) {
	elapsed := time.Since(start).Seconds()
	switch p := ev.Payload.(type) {
	case *rpcgrpc.MuxBandwidthEvent_RouteEstablished:
		r := p.RouteEstablished
		if r.Failed {
			//nolint:errcheck // human-mode log write; errors here aren't actionable
			fmt.Fprintf(w, "[+%6.2fs] R%d ✗ FAILED %s (setup=%s)\n",
				elapsed, r.RouteIndex, r.SetupErr, fmtNs(r.SetupLatencyNs))
			return
		}
		// Compact hops summary: just count + final destination so
		// the row stays one line wide.
		path := ""
		if len(r.Hops) > 0 {
			path = " hops=" + muxBwRenderHopPath(r.Hops)
		}
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] R%d ✓ established setup=%s%s\n",
			elapsed, r.RouteIndex, fmtNs(r.SetupLatencyNs), path)
	case *rpcgrpc.MuxBandwidthEvent_Sample:
		s := p.Sample
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] sample  send=%s recv=%s  cum=%s/%s  active=%d\n",
			elapsed, fmtBps(s.InstantSendBps), fmtBps(s.InstantRecvBps),
			fmtBytes(s.BytesSent), fmtBytes(s.BytesReceived), s.ActiveRoutes)
	case *rpcgrpc.MuxBandwidthEvent_RttProbe:
		r := p.RttProbe
		if r.LatencyNs == 0 && r.Error != "" {
			fmt.Fprintf(w, "[+%6.2fs] probe   seq=%d FAILED %s\n", elapsed, r.Sequence, r.Error) //nolint:errcheck
		}
		// Successful probes are quiet on stdout. Use --json or --output to see every probe.
	case *rpcgrpc.MuxBandwidthEvent_Done:
		d := p.Done
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] done    sent=%s recv=%s  avg=%s/%s  peak=%s/%s  (%s)\n",
			elapsed,
			fmtBytes(d.TotalBytesSent), fmtBytes(d.TotalBytesReceived),
			fmtBps(d.AvgSendBps), fmtBps(d.AvgRecvBps),
			fmtBps(d.PeakSendBps), fmtBps(d.PeakRecvBps),
			d.TerminationReason)
	case *rpcgrpc.MuxBandwidthEvent_Error:
		e := p.Error
		fmt.Fprintf(w, "[+%6.2fs] !!! error: %s: %s\n", elapsed, e.Code, e.Message) //nolint:errcheck
	case *rpcgrpc.MuxBandwidthEvent_RouteFailure:
		f := p.RouteFailure
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] R%d ✗ pump-failed before=%s/%s err=%s\n",
			elapsed, f.RouteIndex,
			fmtBytes(f.BytesSentBeforeFailure), fmtBytes(f.BytesReceivedBeforeFailure),
			f.ErrorMessage)
	case *rpcgrpc.MuxBandwidthEvent_LegLifecycle:
		l := p.LegLifecycle
		id := l.IntermediatePk
		if len(id) > 8 {
			id = id[:8]
		}
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] R%d ⟳ policy %s (gate=%s%s%s)\n",
			elapsed, l.RouteIndex, strings.ToUpper(l.Event), l.GateState,
			leadIf(" via ", id), leadIf(" ", l.TransportKind))
	}
}

// leadIf returns prefix+s when s is non-empty, else "". Keeps the lifecycle
// row compact when a leg has no intermediate / transport kind to show.
func leadIf(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + s
}

// muxBwRenderHopPath chains each hop's From and To into "A→B→C".
func muxBwRenderHopPath(hops []*rpcgrpc.RouteHop) string {
	if len(hops) == 0 {
		return ""
	}
	pieces := make([]string, 0, len(hops)+1)
	pieces = append(pieces, hops[0].From)
	for _, h := range hops {
		pieces = append(pieces, h.To)
	}
	return strings.Join(pieces, "→")
}

// Aggregation

type muxBwTracker struct {
	routeSet     []*rpcgrpc.MuxRouteEstablished
	routeFailure []*rpcgrpc.MuxRouteFailure
	done         *rpcgrpc.MuxBandwidthDone
	srvErr       string
	// lastSample keeps the latest sample for the per-leg lines of the final summary. Totals
	// come from the Done event.
	lastSample *rpcgrpc.MuxBandwidthSample
}

func newMuxBwTracker() *muxBwTracker {
	return &muxBwTracker{}
}

func (t *muxBwTracker) record(ev *rpcgrpc.MuxBandwidthEvent) {
	switch p := ev.Payload.(type) {
	case *rpcgrpc.MuxBandwidthEvent_RouteEstablished:
		t.routeSet = append(t.routeSet, p.RouteEstablished)
	case *rpcgrpc.MuxBandwidthEvent_RouteFailure:
		t.routeFailure = append(t.routeFailure, p.RouteFailure)
	case *rpcgrpc.MuxBandwidthEvent_Sample:
		t.lastSample = p.Sample
	case *rpcgrpc.MuxBandwidthEvent_Done:
		t.done = p.Done
	case *rpcgrpc.MuxBandwidthEvent_Error:
		t.srvErr = p.Error.Message
	}
}

// failed reports a run that ended early or never had a route.
func (t *muxBwTracker) failed() bool {
	return t.srvErr != "" || t.done == nil || !slices.ContainsFunc(t.routeSet,
		func(r *rpcgrpc.MuxRouteEstablished) bool { return !r.Failed })
}

func (t *muxBwTracker) printSummary(w io.Writer) {
	//nolint:errcheck // human-mode summary; errors here aren't actionable
	fmt.Fprintln(w, "\n=== Summary ===")

	if len(t.routeSet) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		//nolint:errcheck // human-mode summary; errors here aren't actionable
		fmt.Fprintln(tw, "route\tstate\tsetup_ms\thops\tpath")
		slices.SortFunc(t.routeSet, func(a, b *rpcgrpc.MuxRouteEstablished) int {
			return cmp.Compare(a.RouteIndex, b.RouteIndex)
		})
		for _, r := range t.routeSet {
			state := "✓"
			if r.Failed {
				state = "✗"
			}
			path := "-"
			if len(r.Hops) > 0 {
				path = muxBwRenderHopPath(r.Hops)
			}
			extra := ""
			if r.Failed {
				extra = " " + r.SetupErr
			}
			//nolint:errcheck // human-mode summary; errors here aren't actionable
			fmt.Fprintf(tw, "R%d\t%s\t%.1f\t%d\t%s%s\n",
				r.RouteIndex, state,
				float64(r.SetupLatencyNs)/1e6, len(r.Hops), path, extra)
		}
		tw.Flush() //nolint:errcheck,gosec
	}

	// Per-leg breakdown from the final sample, with bytes, last rates and
	// intermediate/transport.
	if t.lastSample != nil && len(t.lastSample.Legs) > 0 {
		fmt.Fprintln(w, "\nper-leg (final sample):") //nolint:errcheck
		lw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		//nolint:errcheck // human-mode summary; errors here aren't actionable
		fmt.Fprintln(lw, "leg\talive\ttp\tintermediate\tsent\trecv\tinst_send\tinst_recv")
		legs := t.lastSample.Legs
		slices.SortFunc(legs, func(a, b *rpcgrpc.MuxLegSample) int {
			return cmp.Compare(a.RouteIndex, b.RouteIndex)
		})
		for _, l := range legs {
			alive := "✓"
			if !l.Alive {
				alive = "✗"
			}
			inter := l.IntermediatePk
			if inter == "" {
				inter = "(direct)"
			}
			tp := l.TransportKind
			if tp == "" {
				tp = "-"
			}
			//nolint:errcheck // human-mode summary; errors here aren't actionable
			fmt.Fprintf(lw, "R%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				l.RouteIndex, alive, tp, inter,
				fmtBytes(uint64(l.BytesSent)), fmtBytes(uint64(l.BytesRecv)), //nolint:gosec // non-negative byte totals
				fmtBps(l.InstSendBps), fmtBps(l.InstRecvBps))
		}
		lw.Flush() //nolint:errcheck,gosec
	}

	if t.done == nil {
		if t.srvErr != "" {
			fmt.Fprintf(w, "\nrun ended with server error: %s\n", t.srvErr) //nolint:errcheck
			return
		}
		fmt.Fprintln(w, "\n(no Done event — run interrupted)") //nolint:errcheck
		return
	}

	d := t.done
	fmt.Fprintln(w, "") //nolint:errcheck
	//nolint:errcheck // human-mode summary; errors here aren't actionable
	fmt.Fprintf(w, "routes:    requested=%d established=%d\n",
		d.RoutesRequested, d.RoutesEstablished)
	//nolint:errcheck // human-mode summary; errors here aren't actionable
	fmt.Fprintf(w, "duration:  wall=%s pump=%s setup_total=%s\n",
		fmtNs(d.WallTimeNs), fmtNs(d.PumpTimeNs), fmtNs(d.SetupTotalNs))
	//nolint:errcheck // human-mode summary; errors here aren't actionable
	fmt.Fprintf(w, "sent:      %s  avg=%s  peak=%s\n",
		fmtBytes(d.TotalBytesSent), fmtBps(d.AvgSendBps), fmtBps(d.PeakSendBps))
	//nolint:errcheck // human-mode summary; errors here aren't actionable
	fmt.Fprintf(w, "recv:      %s  avg=%s  peak=%s\n",
		fmtBytes(d.TotalBytesReceived), fmtBps(d.AvgRecvBps), fmtBps(d.PeakRecvBps))
	if d.IdleProbeCount > 0 {
		//nolint:errcheck // human-mode summary; errors here aren't actionable
		fmt.Fprintf(w, "rtt idle:  n=%d  avg=%s  p50=%s  p99=%s  jitter=%s\n",
			d.IdleProbeCount,
			fmtNs(d.IdleProbeAvgNs), fmtNs(d.IdleProbeP50Ns),
			fmtNs(d.IdleProbeP99Ns), fmtNs(d.IdleProbeJitterNs))
	}
	if d.ProbeCount > 0 {
		//nolint:errcheck // human-mode summary; errors here aren't actionable
		fmt.Fprintf(w, "rtt load:  n=%d  avg=%s  p50=%s  p99=%s  jitter=%s\n",
			d.ProbeCount,
			fmtNs(d.ProbeAvgNs), fmtNs(d.ProbeP50Ns),
			fmtNs(d.ProbeP99Ns), fmtNs(d.ProbeJitterNs))
	}
	// Queueing-delay summary needs both distributions non-empty. p99 delta is the headline,
	// with all percentile deltas shown.
	if d.IdleProbeCount > 0 && d.ProbeCount > 0 {
		//nolint:errcheck // human-mode summary; errors here aren't actionable
		fmt.Fprintf(w, "queueing:  Δavg=%s  Δp50=%s  Δp99=%s  Δjitter=%s\n",
			fmtNs(d.ProbeAvgNs-d.IdleProbeAvgNs),
			fmtNs(d.ProbeP50Ns-d.IdleProbeP50Ns),
			fmtNs(d.ProbeP99Ns-d.IdleProbeP99Ns),
			fmtNs(d.ProbeJitterNs-d.IdleProbeJitterNs))
	}
	fmt.Fprintf(w, "reason:    %s\n", d.TerminationReason) //nolint:errcheck
}

// Formatting helpers

// fmtBps, fmtBytes and fmtNs are compact natural-width. The TUI's formatBps and friends
// in mux_bandwidth_tui.go are fixed-width.

func fmtBps(v float64) string {
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.2fGbps", v/1e9)
	case v >= 1e6:
		return fmt.Sprintf("%.2fMbps", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.2fKbps", v/1e3)
	default:
		return fmt.Sprintf("%.0fbps", v)
	}
}

func fmtBytes(v uint64) string {
	f := float64(v)
	switch {
	case f >= 1<<30:
		return fmt.Sprintf("%.2fGiB", f/(1<<30))
	case f >= 1<<20:
		return fmt.Sprintf("%.2fMiB", f/(1<<20))
	case f >= 1<<10:
		return fmt.Sprintf("%.2fKiB", f/(1<<10))
	default:
		return fmt.Sprintf("%dB", v)
	}
}

func fmtNs(ns int64) string {
	switch {
	case ns >= int64(time.Second):
		return fmt.Sprintf("%.2fs", float64(ns)/float64(time.Second))
	case ns >= int64(time.Millisecond):
		return fmt.Sprintf("%.1fms", float64(ns)/float64(time.Millisecond))
	case ns >= int64(time.Microsecond):
		return fmt.Sprintf("%.1fµs", float64(ns)/float64(time.Microsecond))
	default:
		return fmt.Sprintf("%dns", ns)
	}
}

// NDJSON wire (--json and --output)

func emitMuxBwOne(enc *json.Encoder, m protojson.MarshalOptions, ev *rpcgrpc.MuxBandwidthEvent) error {
	typ, payload := classifyMuxBwEvent(ev)
	rawData, err := m.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", typ, err)
	}
	envelope := struct {
		TS   string          `json:"ts"`
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}{
		TS:   time.Unix(0, ev.TimestampNs).UTC().Format(time.RFC3339Nano),
		Type: typ,
		Data: json.RawMessage(rawData),
	}
	return enc.Encode(envelope)
}

func classifyMuxBwEvent(ev *rpcgrpc.MuxBandwidthEvent) (string, proto.Message) {
	switch p := ev.Payload.(type) {
	case *rpcgrpc.MuxBandwidthEvent_RouteEstablished:
		return "route_established", p.RouteEstablished
	case *rpcgrpc.MuxBandwidthEvent_Sample:
		return "sample", p.Sample
	case *rpcgrpc.MuxBandwidthEvent_RttProbe:
		return "rtt_probe", p.RttProbe
	case *rpcgrpc.MuxBandwidthEvent_Done:
		return "done", p.Done
	case *rpcgrpc.MuxBandwidthEvent_Error:
		return "error", p.Error
	case *rpcgrpc.MuxBandwidthEvent_RouteFailure:
		return "route_failure", p.RouteFailure
	case *rpcgrpc.MuxBandwidthEvent_LegLifecycle:
		// policy-bw leg-set changes need this case, or they emit as "unknown" and the gate-2
		// chart cannot show policy events.
		return "leg_lifecycle", p.LegLifecycle
	}
	return "unknown", &rpcgrpc.MuxBandwidthError{}
}

func muxBwSignalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()
	return ctx, cancel
}
