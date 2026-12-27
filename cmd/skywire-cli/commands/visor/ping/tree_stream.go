// Package ping cmd/skywire-cli/commands/visor/ping/tree_stream.go c4-vis-cli
//
// Thin client of the StreamPingTree RPC, where the visor does the BFS. It prints human
// rows with a per-hop summary, or NDJSON with --json.
package ping

import (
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
	streamMaxLevel    int
	streamHops        int
	streamTries       int
	streamSize        int
	streamConcurrency int
	streamOnlineOnly  bool
	streamMinVersion  string
	streamUseTpLat    bool
	streamDmsgOnly    bool
	streamDmsgPreChk  bool
	streamRetries     int
	streamDryRun      bool
	streamTimeout     time.Duration
	streamSetupTO     time.Duration
	streamJSON        bool
	streamQuiet       bool
	streamOutFile     string
)

func init() {
	pingTreeStreamCmd.Flags().IntVarP(&streamMaxLevel, "max-level", "l", 0,
		"maximum BFS depth (0 = unlimited until expansion exhausts)")
	pingTreeStreamCmd.Flags().IntVar(&streamHops, "hops", 0,
		"ping ONLY entries at exactly N hops; other levels are discovered but not pinged")
	pingTreeStreamCmd.Flags().IntVarP(&streamTries, "tries", "t", 1,
		"per-transport ping count; PingResult carries aggregated stats")
	pingTreeStreamCmd.Flags().IntVarP(&streamSize, "size", "s", 2,
		"packet size in KB")
	pingTreeStreamCmd.Flags().IntVarP(&streamConcurrency, "concurrency", "c", 16,
		"max in-flight pings per BFS level")
	pingTreeStreamCmd.Flags().BoolVarP(&streamOnlineOnly, "online", "g", false,
		"only ping visors marked online in the uptime tracker")
	pingTreeStreamCmd.Flags().StringVarP(&streamMinVersion, "version", "v", "",
		"filter by minimum visor version (semver)")
	pingTreeStreamCmd.Flags().BoolVar(&streamUseTpLat, "use-transport-latency", true,
		"at level 1: skip the live ping when the transport already has a smoothed RTT in TransportSummary.LatencyMS")
	pingTreeStreamCmd.Flags().BoolVar(&streamDmsgOnly, "dmsg-only", false,
		"force the ping path to ride DMSG instead of the skywire router")
	pingTreeStreamCmd.Flags().BoolVar(&streamDmsgPreChk, "dmsg-precheck", false,
		"probe DMSG reachability before each route ping; discards unreachable visors early")
	pingTreeStreamCmd.Flags().IntVar(&streamRetries, "retries", 0,
		"retry attempts on failed pings")
	pingTreeStreamCmd.Flags().BoolVar(&streamDryRun, "dry-run", false,
		"discovery only; no PingResult events fire (every entry marked latency_source=skipped)")
	pingTreeStreamCmd.Flags().DurationVarP(&streamTimeout, "timeout", "o", 30*time.Second,
		"per-ping timeout (after route setup)")
	pingTreeStreamCmd.Flags().DurationVar(&streamSetupTO, "setup-timeout", 30*time.Second,
		"per-transport route-setup timeout")
	pingTreeStreamCmd.Flags().BoolVarP(&streamQuiet, "quiet", "q", false,
		"in human mode: suppress per-event rows and print only the final summary")
	pingTreeStreamCmd.Flags().StringVarP(&streamOutFile, "output", "O", "",
		"append NDJSON of every event to FILE (independent of stdout mode)")

	RootCmd.AddCommand(pingTreeStreamCmd)
}

var pingTreeStreamCmd = &cobra.Command{
	Use:   "tree-stream",
	Short: "Stream a server-side BFS ping-tree as human-readable rows + summary (or NDJSON with --json)",
	Long: `Stream a server-side BFS ping-tree.

The visor walks its own neighborhood breadth-first and streams one
event per discovered transport, per ping result, per level boundary,
plus a final run summary.

Default stdout: human-readable rows + a final aggregation table
showing succeeded / failed counts and avg/p50/p99/jitter grouped by
hop count. The Synth-directive latency-vs-hops measurement reads
directly from this table — no jq pipeline required.

--json: emit NDJSON instead. One JSON object per stdout line:
  {"ts":"<RFC3339Nano>","type":"<event>","data":{...}}

--output FILE: write the NDJSON to FILE regardless of stdout mode,
so harness consumers can capture machine-readable data while the
operator watches the human stream.

Event types (visible in --json or in --output FILE):
  discovered     — BFS added (transport, peer) to the level-N candidate set
  ping_result    — ping (or transport_summary cache hit) completed
  level_done     — every transport at level N has resolved
  run_done       — terminal event; carries totals + termination_reason
  status_update  — informational progress (in-flight count, phase)
  server_error   — unrecoverable condition; stream closes after this

Examples:

  # Latency + jitter as a function of hops (Synth's directive):
  skywire cli visor ping tree-stream --hops 1 --tries 5
  skywire cli visor ping tree-stream --hops 2 --tries 5 -l 2
  skywire cli visor ping tree-stream --hops 3 --tries 5 -l 3

  # Same as above but keep only the summary table:
  skywire cli visor ping tree-stream --hops 2 --tries 5 -l 2 --quiet

  # Capture NDJSON for offline analysis while watching live rows:
  skywire cli visor ping tree-stream --tries 5 --output /tmp/tree.ndjson

  # Discovery only, no pings (visualize the reachable graph):
  skywire cli visor ping tree-stream --dry-run --max-level 2

The TUI variant is 'cli visor ping tree' for interactive use.`,
	Run: runPingTreeStream,
}

// runPingTreeStream sends each event to stdout as human rows or NDJSON (--json), and also
// to --output when set.
func runPingTreeStream(cmd *cobra.Command, _ []string) {
	// The persistent --json, not a second flag of our own.
	streamJSON = cliout.JSONMode(cmd)
	ctx, cancel := signalContext()
	defer cancel()

	client, err := rpcgrpc.NewPingClient(clirpc.AddrOfRun())
	if err != nil {
		cmdutil.Eprintf("error: gRPC client connect: %v\n", err)
		cmdutil.Exit(1)
	}
	defer client.Close() //nolint:errcheck

	// These int flags never realistically exceed int32, so nolint beats clamping.
	req := &rpcgrpc.PingTreeRequest{
		MaxLevel:            int32(streamMaxLevel), //nolint:gosec
		Hops:                int32(streamHops),     //nolint:gosec
		Tries:               int32(streamTries),    //nolint:gosec
		PacketSizeKb:        int32(streamSize),     //nolint:gosec
		PingTimeoutNs:       streamTimeout.Nanoseconds(),
		SetupTimeoutNs:      streamSetupTO.Nanoseconds(),
		Concurrency:         int32(streamConcurrency), //nolint:gosec
		OnlineOnly:          streamOnlineOnly,
		MinVersion:          streamMinVersion,
		UseTransportLatency: streamUseTpLat,
		DmsgOnly:            streamDmsgOnly,
		DmsgPreCheck:        streamDmsgPreChk,
		Retries:             int32(streamRetries), //nolint:gosec
		DryRun:              streamDryRun,
	}

	stream, err := client.StreamPingTree(ctx, req)
	if err != nil {
		cmdutil.Eprintf("error: StreamPingTree call: %v\n", err)
		cmdutil.Exit(1)
	}

	// File tee (always NDJSON when --output is set).
	var fileEnc *json.Encoder
	if streamOutFile != "" {
		f, fErr := os.OpenFile(streamOutFile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0644) //nolint:gosec
		if fErr != nil {
			cmdutil.Eprintf("error: open --output file: %v\n", fErr)
			cmdutil.Exit(1)
		}
		defer f.Close() //nolint:errcheck
		fileEnc = json.NewEncoder(f)
	}

	stdoutEnc := json.NewEncoder(cmdutil.Stdout())
	marshaler := protojson.MarshalOptions{
		UseProtoNames:   true, // snake_case fields, matches proto declarations
		EmitUnpopulated: false,
	}

	stats := newPingTreeStats()
	failed := false
	startedAt := time.Now()

	if !streamJSON && !streamQuiet {
		cmdutil.Eprintln(treeStreamHumanHeader(req))
	}

	for {
		ev, recvErr := stream.Recv()
		if recvErr != nil {
			if streamClosed(recvErr) {
				break
			}
			cmdutil.Eprintf("error: stream recv: %v\n", recvErr)
			cmdutil.Exit(1)
		}

		// Always update stats so the summary is correct regardless of
		// stdout mode.
		stats.record(ev)
		if ev.GetServerError() != nil {
			failed = true
		}

		// File tee always emits NDJSON.
		if fileEnc != nil {
			if err := emitOne(fileEnc, marshaler, ev); err != nil {
				cmdutil.Eprintf("error: emit to file: %v\n", err)
				cmdutil.Exit(1)
			}
		}

		// Stdout mode dispatch.
		switch {
		case streamJSON:
			if err := emitOne(stdoutEnc, marshaler, ev); err != nil {
				cmdutil.Eprintf("error: emit: %v\n", err)
				cmdutil.Exit(1)
			}
		case streamQuiet:
			// Suppress per-event rows; summary still prints at end.
		default:
			emitHumanRow(cmdutil.Stdout(), ev, startedAt)
		}
	}

	// Final summary in human modes (default + --quiet). In --json
	// mode the consumer parses run_done out of the NDJSON stream.
	if !streamJSON {
		stats.printSummary(cmdutil.Stdout())
	}
	if failed {
		cmdutil.Exit(1)
	}
}

// Human output

// treeStreamHumanHeader is the run banner, printed to stderr so redirected stdout stays
// clean.
func treeStreamHumanHeader(req *rpcgrpc.PingTreeRequest) string {
	var parts []string
	if req.Hops > 0 {
		parts = append(parts, fmt.Sprintf("hops=%d", req.Hops))
	}
	if req.MaxLevel > 0 {
		parts = append(parts, fmt.Sprintf("max-level=%d", req.MaxLevel))
	}
	if req.Tries > 0 {
		parts = append(parts, fmt.Sprintf("tries=%d", req.Tries))
	}
	if req.DryRun {
		parts = append(parts, "dry-run")
	}
	return fmt.Sprintf("ping tree-stream → %s", strings.Join(parts, " "))
}

// emitHumanRow prints one event per line. Discovered events are skipped as they flood the
// output, but --output still has them.
func emitHumanRow(w io.Writer, ev *rpcgrpc.PingTreeEvent, start time.Time) {
	elapsed := time.Since(start).Seconds()
	switch p := ev.Payload.(type) {
	case *rpcgrpc.PingTreeEvent_PingResult:
		r := p.PingResult
		glyph := "✓"
		if r.Canceled {
			glyph = "⊘"
		} else if r.Failed {
			glyph = "✗"
		}
		srcTag := "[live ]"
		if r.LatencySource == "transport_summary" {
			srcTag = "[cache]"
		} else if r.LatencySource == "skipped" {
			srcTag = "[skip ]"
		}
		statsBlock := ""
		if r.Failed {
			msg := r.PingErr
			if msg == "" {
				msg = r.SetupErr
			}
			if msg == "" {
				msg = r.CalcErr
			}
			statsBlock = msg
		} else if r.SampleCount > 1 {
			statsBlock = fmt.Sprintf("avg=%.1fms p50=%.1fms p99=%.1fms jit=%.1fms n=%d",
				float64(r.PingAvgNs)/1e6,
				float64(r.PingP50Ns)/1e6,
				float64(r.PingP99Ns)/1e6,
				float64(r.JitterNs)/1e6,
				r.SampleCount)
		} else {
			statsBlock = fmt.Sprintf("avg=%.1fms n=%d",
				float64(r.PingAvgNs)/1e6, r.SampleCount)
		}
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] %s L%d hops=%d %s  %s  %s  %s\n",
			elapsed, glyph, r.Level, hopsFromLevel(r.Level), r.RemotePk, r.TpType, srcTag, statsBlock)
	case *rpcgrpc.PingTreeEvent_LevelDone:
		l := p.LevelDone
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] --- level %d done: attempted=%d succeeded=%d failed=%d skipped_cached=%d ---\n",
			elapsed, l.Level, l.Attempted, l.Succeeded, l.Failed, l.SkippedCached)
	case *rpcgrpc.PingTreeEvent_RunDone:
		r := p.RunDone
		//nolint:errcheck // human-mode log write; errors here aren't actionable
		fmt.Fprintf(w, "[+%6.2fs] === run done: discovered=%d pinged=%d succ=%d fail=%d wall=%dms (%s) ===\n",
			elapsed, r.TotalDiscovered, r.TotalPinged, r.TotalSucceeded, r.TotalFailed,
			r.WallTimeNs/1e6, r.TerminationReason)
	case *rpcgrpc.PingTreeEvent_ServerError:
		e := p.ServerError
		fmt.Fprintf(w, "[+%6.2fs] !!! server error: %s: %s\n", elapsed, e.Code, e.Message) //nolint:errcheck
	}
}

// hopsFromLevel converts a 1-indexed BFS level to hops. Level 1, a direct neighbor, is
// 1 hop.
func hopsFromLevel(level int32) int32 {
	return level
}

// Aggregation (per-hop summary)

// hopAgg holds per-hop-count stats. Only successful pings enter latency averages, while
// failures count in attempted and failed.
type hopAgg struct {
	attempted     int
	succeeded     int
	failed        int
	skippedCached int
	avgSum        float64
	p50Sum        float64
	p99Sum        float64
	jitterSum     float64
	avgN          int
}

type pingTreeStats struct {
	perHops map[int32]*hopAgg
	runDone *rpcgrpc.PingTreeRunDone
}

func newPingTreeStats() *pingTreeStats {
	return &pingTreeStats{perHops: make(map[int32]*hopAgg)}
}

func (s *pingTreeStats) record(ev *rpcgrpc.PingTreeEvent) {
	switch p := ev.Payload.(type) {
	case *rpcgrpc.PingTreeEvent_PingResult:
		r := p.PingResult
		h := s.bucket(r.Level)
		h.attempted++
		switch {
		case r.Failed || r.Canceled:
			h.failed++
		case r.LatencySource == "skipped":
			h.skippedCached++
		default:
			h.succeeded++
			if r.LatencySource == "transport_summary" {
				h.skippedCached++
			}
			h.avgSum += float64(r.PingAvgNs) / 1e6
			h.p50Sum += float64(r.PingP50Ns) / 1e6
			h.p99Sum += float64(r.PingP99Ns) / 1e6
			h.jitterSum += float64(r.JitterNs) / 1e6
			h.avgN++
		}
	case *rpcgrpc.PingTreeEvent_RunDone:
		s.runDone = p.RunDone
	}
}

func (s *pingTreeStats) bucket(level int32) *hopAgg {
	if h, ok := s.perHops[level]; ok {
		return h
	}
	h := &hopAgg{}
	s.perHops[level] = h
	return h
}

// printSummary writes the per-hop-count table with tabwriter.
func (s *pingTreeStats) printSummary(w io.Writer) {
	if len(s.perHops) == 0 {
		fmt.Fprintln(w, "\n(no ping results)") //nolint:errcheck
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "\n=== Per-hop summary (avg across entries) ===")                                 //nolint:errcheck
	fmt.Fprintln(tw, "hops\tattempted\tsucceeded\tfailed\tcached\tavg_ms\tp50_ms\tp99_ms\tjitter_ms") //nolint:errcheck

	keys := make([]int32, 0, len(s.perHops))
	for k := range s.perHops {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, k := range keys {
		h := s.perHops[k]
		var avgStr, p50Str, p99Str, jitStr string
		if h.avgN > 0 {
			avgStr = fmt.Sprintf("%.2f", h.avgSum/float64(h.avgN))
			p50Str = fmt.Sprintf("%.2f", h.p50Sum/float64(h.avgN))
			p99Str = fmt.Sprintf("%.2f", h.p99Sum/float64(h.avgN))
			jitStr = fmt.Sprintf("%.2f", h.jitterSum/float64(h.avgN))
		} else {
			avgStr, p50Str, p99Str, jitStr = "-", "-", "-", "-"
		}
		//nolint:errcheck // human-mode summary; errors here aren't actionable
		fmt.Fprintf(tw, "%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\t%s\n",
			hopsFromLevel(k), h.attempted, h.succeeded, h.failed, h.skippedCached,
			avgStr, p50Str, p99Str, jitStr)
	}
	tw.Flush() //nolint:errcheck,gosec

	if s.runDone != nil {
		//nolint:errcheck // human-mode summary; errors here aren't actionable
		fmt.Fprintf(w, "\ntotals: discovered=%d pinged=%d succeeded=%d failed=%d wall=%dms reason=%s\n",
			s.runDone.TotalDiscovered, s.runDone.TotalPinged,
			s.runDone.TotalSucceeded, s.runDone.TotalFailed,
			s.runDone.WallTimeNs/1e6, s.runDone.TerminationReason)
	}
}

// NDJSON wire (--json and --output)

// emitOne writes one NDJSON line: envelope with type+ts+data.
func emitOne(enc *json.Encoder, m protojson.MarshalOptions, ev *rpcgrpc.PingTreeEvent) error {
	typ, payload := classifyPayload(ev)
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

// classifyPayload returns the event type and proto message. A new oneof variant only
// needs an update here.
func classifyPayload(ev *rpcgrpc.PingTreeEvent) (string, proto.Message) {
	switch p := ev.Payload.(type) {
	case *rpcgrpc.PingTreeEvent_Discovered:
		return "discovered", p.Discovered
	case *rpcgrpc.PingTreeEvent_PingResult:
		return "ping_result", p.PingResult
	case *rpcgrpc.PingTreeEvent_LevelDone:
		return "level_done", p.LevelDone
	case *rpcgrpc.PingTreeEvent_RunDone:
		return "run_done", p.RunDone
	case *rpcgrpc.PingTreeEvent_StatusUpdate:
		return "status_update", p.StatusUpdate
	case *rpcgrpc.PingTreeEvent_ServerError:
		return "server_error", p.ServerError
	default:
		// Unknown payload — emit an empty data block under a stable
		// type so consumers don't crash on unexpected events.
		return "unknown", &rpcgrpc.PingTreeStatusUpdate{}
	}
}

// signalContext returns a context canceled on SIGINT or SIGTERM.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()
	return ctx, cancel
}
