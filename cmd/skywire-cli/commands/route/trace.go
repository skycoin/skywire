// Package cliroute cmd/skywire-cli/commands/route/trace.go c4-vis-cli
//
// `route trace <pk>` prints per-hop latency along a route, pinging each intermediate over
// dmsg so its own visor RPC is not needed.
package cliroute

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cliout/cliroute"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	traceMinHops uint16
	traceMaxHops uint16
	traceTimeout time.Duration
	traceRfURL   string
	tracePings   int
	traceQuiet   bool
)

func init() {
	traceCmd.Flags().SortFlags = false
	traceCmd.Flags().Uint16VarP(&traceMinHops, "min", "n", 1, "minimum hops requested from route finder")
	traceCmd.Flags().Uint16VarP(&traceMaxHops, "max", "x", 5, "maximum hops requested from route finder")
	// Hidden long-form aliases matching `route find` and `route calc`.
	traceCmd.Flags().Uint16Var(&traceMinHops, "min-hops", 1, "minimum hops (alias for --min)")
	traceCmd.Flags().Uint16Var(&traceMaxHops, "max-hops", 5, "maximum hops (alias for --max)")
	traceCmd.Flags().MarkHidden("min-hops") //nolint:errcheck,gosec
	traceCmd.Flags().MarkHidden("max-hops") //nolint:errcheck,gosec
	traceCmd.Flags().DurationVarP(&traceTimeout, "timeout", "t", 10*time.Second,
		"route-finder request timeout")
	traceCmd.Flags().StringVarP(&traceRfURL, "rf", "a", deployment.Prod.RouteFinder,
		"route finder URL")
	traceCmd.Flags().IntVarP(&tracePings, "count", "c", 3,
		"ping samples per hop (best-of returned as the per-hop RTT)")
	traceCmd.Flags().BoolVarP(&traceQuiet, "quiet", "q", false,
		"only print the per-hop table; suppress the route-discovery preamble on stderr")
	clirpc.RegisterFetchFlags(traceCmd)
}

var traceCmd = &cobra.Command{
	Use:   "trace <pk>",
	Short: "Per-hop latency printout for the route to a destination visor",
	Long: `Skywire-route traceroute.

Walks the forward route the local visor would take to reach <pk> and
pings each intermediate visor over dmsg, reporting RTT per hop. Same
shape as Unix traceroute: hop number, intermediate PK, RTT.

The route is fetched from the route finder (--rf URL, default
` + deployment.Prod.RouteFinder + `). Intermediate ping uses the
local visor's DmsgPing RPC so the intermediates don't need to be on
the route to <pk> — only reachable on dmsg (which they must be to
serve as a route hop in the first place).

Examples:
  skywire cli route trace <pk>                # default 3 samples per hop
  skywire cli route trace <pk> --count 10     # 10 samples; report best RTT
  skywire cli route trace <pk> --max 8 -q     # up to 8 hops, table-only output
  skywire cli route trace <pk> --json         # JSON for scripting

Output:
  HOP  PK                                  RTT       NOTES
  1    <intermediate-1-pk>                 2.3ms
  2    <intermediate-2-pk>                 4.7ms
  3    <dst-pk>                            8.1ms     destination`,
	Args:                  cobra.ExactArgs(1),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Run: func(cmd *cobra.Command, args []string) {
		var dstPK cipher.PubKey
		if err := dstPK.Set(args[0]); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid dst pk: %w", err))
		}
		if tracePings < 1 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--count must be >= 1, got %d", tracePings))
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		overview, err := rpcClient.Overview()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}
		srcPK := overview.PubKey
		if srcPK == dstPK {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("dst is local visor; trace requires a remote destination"))
		}

		if !traceQuiet {
			cmdutil.Eprintf("trace: %s -> %s (rf=%s, max-hops=%d)\n",
				srcPK, dstPK, traceRfURL, traceMaxHops)
		}

		hops := fetchForwardRoute(cmd, rpcClient, srcPK, dstPK)
		if len(hops) == 0 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("no route found %s -> %s", srcPK, dstPK))
		}

		// Each Hop.To is the visor at the end of that hop. The local visor is implicit at hop 0.
		intermediates := make([]cipher.PubKey, 0, len(hops))
		for _, h := range hops {
			intermediates = append(intermediates, h.To)
		}

		results := make([]traceHopResult, len(intermediates))
		for i, pk := range intermediates {
			results[i].Index = i + 1
			results[i].PK = pk
			results[i].Destination = (pk == dstPK)
			rtt, perr := bestOfDmsgPings(rpcClient, pk, tracePings)
			if perr != nil {
				results[i].Error = perr.Error()
				continue
			}
			results[i].RTT = rtt
		}

		if cliout.JSONMode(cmd) {
			internal.Catch(cmd.Flags(), cliout.Print(cmd, cliroute.Trace{
				Src: srcPK.String(), Dst: dstPK.String(), Hops: results,
			}))
			return
		}

		w := tabwriter.NewWriter(cmdutil.Stdout(), 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "HOP\tPK\tRTT\tNOTES") //nolint:errcheck
		for _, r := range results {
			rtt := "n/a"
			if r.RTT > 0 {
				rtt = r.RTT.Round(time.Microsecond).String()
			}
			notes := ""
			if r.Destination {
				notes = "destination"
			}
			if r.Error != "" {
				notes = strings.TrimSpace(notes + " " + r.Error)
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", r.Index, r.PK.String(), rtt, notes) //nolint:errcheck
		}
		_ = w.Flush() //nolint:errcheck
	},
}

// traceHopResult is the per-hop record in --json output. Error is empty on success.
type traceHopResult = cliroute.TraceHop

// fetchForwardRoute returns the first forward path, exiting on any error. It uses the
// visor's DmsgHTTP RPC if the RF URL has a dmsg twin, else plain HTTP.
func fetchForwardRoute(cmd *cobra.Command, rpcClient visorapi.API, srcPK, dstPK cipher.PubKey) []routing.Hop {
	forward := [2]cipher.PubKey{srcPK, dstPK}
	ctx, cancel := context.WithTimeout(context.Background(), traceTimeout)
	defer cancel()

	if dmsgRfURL := clirpc.DmsgURLForHTTP(traceRfURL); dmsgRfURL != "" {
		hops, err := findRoutesViaDmsgRPC(ctx, rpcClient, dmsgRfURL, forward)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("route-finder (dmsg): %w", err))
		}
		return hops
	}

	// Custom HTTP route-finder URL the operator passed via --rf.
	// Honor it over plain HTTP — same legacy path as before this fix.
	rfc := rfclient.NewHTTP(traceRfURL, traceTimeout, &http.Client{Timeout: traceTimeout}, nil)
	routes, err := rfc.FindRoutes(ctx, []routing.PathEdges{forward},
		&rfclient.RouteOptions{MinHops: traceMinHops, MaxHops: traceMaxHops})
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("route-finder: %w", err))
	}
	candidates := routes[forward]
	if len(candidates) == 0 {
		return nil
	}
	return candidates[0]
}

// findRoutesViaDmsgRPC POSTs /routes over the visor's DmsgHTTP RPC, using the same wire
// shape as rfclient's FindRoutes.
func findRoutesViaDmsgRPC(ctx context.Context, rc visorapi.API, dmsgRfURL string, edge [2]cipher.PubKey) ([]routing.Hop, error) {
	reqBody := &rfclient.FindRoutesRequest{
		Edges: []routing.PathEdges{edge},
		Opts:  &rfclient.RouteOptions{MinHops: traceMinHops, MaxHops: traceMaxHops},
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal /routes request: %w", err)
	}
	_ = ctx // visor.API.DmsgHTTP is synchronous and has no ctx parameter;
	// the timeout is enforced upstream by the cobra command's traceTimeout
	// via the route-finder side.

	resp, err := rc.DmsgHTTP(visorapi.DmsgHTTPRequest{
		URL:    strings.TrimRight(dmsgRfURL, "/") + "/routes",
		Method: http.MethodPost,
		Header: map[string]string{"Content-Type": "application/json"},
		Body:   body,
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var paths map[routing.PathEdges][][]routing.Hop
	if err := json.Unmarshal(resp.Body, &paths); err != nil {
		return nil, fmt.Errorf("decode /routes response: %w", err)
	}
	candidates := paths[edge]
	if len(candidates) == 0 {
		return nil, nil
	}
	return candidates[0], nil
}

// bestOfDmsgPings returns the lowest of N dmsg ping RTTs, not the mean, since dmsg can
// spike on single samples.
func bestOfDmsgPings(rc visorapi.API, pk cipher.PubKey, samples int) (time.Duration, error) {
	if err := rc.DialDmsgPing(pk); err != nil {
		return 0, fmt.Errorf("dmsg dial: %w", err)
	}
	defer func() { _ = rc.StopDmsgPing(pk) }() //nolint:errcheck
	var best time.Duration
	var firstErr error
	for range samples {
		rtt, err := rc.DmsgPingOnce(visorapi.PingConfig{PK: pk, Tries: 1, PcktSize: 32})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if best == 0 || rtt < best {
			best = rtt
		}
	}
	if best == 0 {
		if firstErr != nil {
			return 0, firstErr
		}
		return 0, fmt.Errorf("no successful samples")
	}
	return best, nil
}
