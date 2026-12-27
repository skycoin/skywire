// Package ping cmd/skywire-cli/commands/visor/ping/ping.go c4-vis-cli
package ping

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	tries          int
	pcktSize       int
	pubVisCount    int
	localRoute     bool
	createTp       bool
	tpType         string
	useDmsg        bool
	showRoute      bool
	routeSpec      string
	pingTimeout    time.Duration
	setupTimeout   time.Duration
	allDmsgServers bool
	dmsgServerPK   string
)

// parseRouteSpec parses an explicit route to pin, accepting the JSON emitted by
// `skywire cli route find` / `route calc` — {"forward":[...],"reverse":[...]}
// with routing.Hop entries — either inline or as @<file>. When reverse is empty
// it is mirrored from forward (reverse order, From/To swapped, same transport
// ID, since transports are bidirectional). Pinning a fixed route is what makes a
// cascade-vs-legacy A/B valid: the same intermediates carry both arms.
func parseRouteSpec(spec string) (fwd, rev []rpcgrpc.RouteHopDetail, err error) {
	data := []byte(spec)
	if after, ok := strings.CutPrefix(spec, "@"); ok {
		data, err = os.ReadFile(after) //nolint:gosec
		if err != nil {
			return nil, nil, fmt.Errorf("read route file: %w", err)
		}
	}
	var r struct {
		Forward []routing.Hop `json:"forward"`
		Reverse []routing.Hop `json:"reverse"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, nil, fmt.Errorf("parse --route JSON (expects route find/calc output): %w", err)
	}
	if len(r.Forward) == 0 {
		return nil, nil, fmt.Errorf("--route has no forward hops")
	}
	toDetail := func(h routing.Hop) rpcgrpc.RouteHopDetail {
		return rpcgrpc.RouteHopDetail{TpID: h.TpID.String(), From: h.From.String(), To: h.To.String()}
	}
	for _, h := range r.Forward {
		fwd = append(fwd, toDetail(h))
	}
	if len(r.Reverse) > 0 {
		for _, h := range r.Reverse {
			rev = append(rev, toDetail(h))
		}
	} else {
		for _, h := range slices.Backward(r.Forward) {

			rev = append(rev, rpcgrpc.RouteHopDetail{TpID: h.TpID.String(), From: h.To.String(), To: h.From.String()})
		}
	}
	return fwd, rev, nil
}

func init() {
	// Register flags on RootCmd so they work with `ping <pk> --flags`
	RootCmd.Flags().IntVarP(&tries, "tries", "t", 1, "Number of tries")
	RootCmd.Flags().IntVarP(&pcktSize, "size", "s", 2, "Size of packet, in KB, default is 2KB")
	RootCmd.Flags().BoolVar(&localRoute, "local-route", false, "Calculate routes locally using cached TPD data instead of querying route finder")
	RootCmd.Flags().BoolVar(&createTp, "create-tp", false, "Create a direct transport to the target if none exists")
	RootCmd.Flags().StringVar(&tpType, "tp-type", "stcpr", "Transport type to create when using --create-tp (stcpr or sudph)")
	RootCmd.Flags().BoolVar(&useDmsg, "dmsg", false, "Ping over dmsg connection instead of skywire route")
	RootCmd.Flags().BoolVar(&showRoute, "show-route", false, "Show the route hops used for the ping")
	RootCmd.Flags().StringVar(&routeSpec, "route", "", "Pin an explicit route, skipping route calculation. Accepts `route find`/`route calc` JSON ({\"forward\":[...],\"reverse\":[...]}) inline or as @<file>; reverse is mirrored from forward if omitted. Forces the same intermediates across a cascade-vs-legacy A/B.")
	RootCmd.Flags().DurationVarP(&pingTimeout, "timeout", "o", 0, "Timeout per ping attempt; fails if exceeded (e.g., 5s, 30s)")
	RootCmd.Flags().DurationVar(&setupTimeout, "setup-timeout", 30*time.Second, "Timeout for route setup phase")
	RootCmd.Flags().BoolVar(&allDmsgServers, "all-servers", false, "Ping through all DMSG servers the remote visor is connected to (only with --dmsg)")
	RootCmd.Flags().StringVar(&dmsgServerPK, "via-server", "", "Ping through specific DMSG server (only with --dmsg)")

	// Set RootCmd.Run to handle direct PK arguments
	RootCmd.Run = pingCmd.Run
	RootCmd.Args = cobra.ArbitraryArgs // Allow args so subcommands or PK can be passed

	RootCmd.AddCommand(testCmd)
	testCmd.Flags().IntVarP(&tries, "tries", "t", 1, "Number of tries per public visors")
	testCmd.Flags().IntVarP(&pcktSize, "size", "s", 2, "Size of packet, in KB, default is 2KB")
	testCmd.Flags().IntVarP(&pubVisCount, "count", "c", 2, "Count of Public Visors for using in test.")

	RootCmd.AddCommand(stopAllPingsCmd)
}

// progressPrintf prints what is not a result, to stderr when stdout is read by
// a program.
func progressPrintf(cmd *cobra.Command) func(format string, args ...any) {
	if cliout.MachineMode(cmd) {
		return func(format string, args ...any) { cmdutil.Eprintf(format, args...) }
	}
	return func(format string, args ...any) { cmdutil.Printf(format, args...) }
}

var pingCmd = &cobra.Command{
	Use:   "<pk>",
	Short: "Ping the visor with given pk",
	Long: `
  Creates a route to the visor with the provided public key and measures
  round-trip latency. Requires an existing transport to the target visor
  unless --create-tp is specified.

  Use --dmsg to ping over a dmsg connection instead of a skywire route.
  This is useful for testing dmsg connectivity without transports.

  Use --all-servers with --dmsg to ping through all DMSG servers the
  remote visor is connected to. This helps identify which servers have
  the best connectivity.`,
	Run: func(cmd *cobra.Command, args []string) {
		// If no args provided, show help
		if len(args) == 0 {
			cmd.Help() //nolint:errcheck,gosec
			return
		}
		pk := internal.ParsePK(cmd.Flags(), "pk", args[0])
		progress := progressPrintf(cmd)

		// Create transport if requested (only for skywire route mode)
		if createTp && !useDmsg {
			rpcClient, err := clirpc.Client(cmd.Flags())
			if err != nil {
				cmdutil.Exit(1)
			}
			progress("Creating %s transport to %s...\n", tpType, pk)
			_, err = rpcClient.AddTransport(pk, tpType, 30*time.Second, "", false, false)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to create transport: %w", err))
			}
			progress("Transport created.\n")
		}

		// Use gRPC streaming for real-time output
		grpcClient, err := rpcgrpc.NewPingClient(clirpc.AddrOfRun())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to connect to gRPC server: %w", err))
		}
		defer grpcClient.Close() //nolint:errcheck

		// Create context that cancels on SIGINT/SIGTERM
		// Note: pingTimeout is passed to the server and applies only to the ping phase
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			progress("\nCanceled.\n")
			cancel()
		}()

		replies := 0
		// Callback for ping results
		callback := func(seq int32, latency time.Duration, setup bool, routeHops []rpcgrpc.RouteHopDetail, serverPK string, routeCalcTime time.Duration, pingErr error) {
			if setup {
				if useDmsg {
					progress("Dmsg dial: %0.2f ms", 1000*latency.Seconds())
					if serverPK != "" {
						progress(" (via server %s)", serverPK)
					}
					progress("\n")
				} else {
					// Show calculation time separately if local route mode
					if routeCalcTime > 0 {
						progress("Route calc: %0.2f ms, Setup: %0.2f ms (total: %0.2f ms)\n",
							1000*routeCalcTime.Seconds(), 1000*(latency-routeCalcTime).Seconds(), 1000*latency.Seconds())
					} else {
						progress("Route setup: %0.2f ms\n", 1000*latency.Seconds())
					}
					// Print route if requested and available
					if showRoute && len(routeHops) > 0 {
						// Format matching route finder: [From -> To @ TpID (type) ...]
						progress("Route: [")
						for i, hop := range routeHops {
							if i > 0 {
								progress(" ")
							}
							progress("%s -> %s @ %s (%s)", hop.From, hop.To, hop.TpID, hop.TpType)
						}
						progress("]\n")
					}
				}
				return
			}
			if pingErr != nil {
				if useDmsg {
					progress("Dmsg Ping %d: error: %v\n", seq, pingErr)
				} else {
					progress("Ping %d: error: %v\n", seq, pingErr)
				}
				return
			}
			replies++
			if useDmsg {
				internal.PrintOutput(cmd.Flags(), latency, fmt.Sprintf("Dmsg Ping %d: %0.2f ms | Speed: %0.3f KB/s\n", seq, 1000*latency.Seconds(), float64(pcktSize)/float64(latency.Seconds())))
			} else {
				internal.PrintOutput(cmd.Flags(), latency, fmt.Sprintf("Ping %d: %0.2f ms | Speed: %0.3f KB/s\n", seq, 1000*latency.Seconds(), float64(pcktSize)/float64(latency.Seconds())))
			}
		}

		if useDmsg {
			// Handle --all-servers mode: ping through each DMSG server the remote visor is connected to
			if allDmsgServers {
				servers, err := grpcClient.GetRemoteDmsgServers(ctx, pk.String())
				if err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to get remote DMSG servers: %w", err))
				}
				if len(servers) == 0 {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("remote visor not connected to any DMSG servers"))
				}
				progress("Remote visor is connected to %d DMSG server(s)\n", len(servers))
				for i, server := range servers {
					progress("\n=== Server %d/%d: %s ===\n", i+1, len(servers), server)
					err = grpcClient.StreamDmsgPing(ctx, pk.String(), int32(tries), int32(pcktSize), pingTimeout, server, callback)
					if err != nil {
						if ctx.Err() != nil {
							return
						}
						progress("Error: %v\n", err)
					}
				}
				if replies == 0 {
					cmdutil.Exit(1)
				}
				return
			}

			// Normal DMSG ping (optionally via specific server)
			progress("Dialing dmsg ping to %s...\n", pk)
			err = grpcClient.StreamDmsgPing(ctx, pk.String(), int32(tries), int32(pcktSize), pingTimeout, dmsgServerPK, callback)
		} else if routeSpec != "" {
			fwd, rev, perr := parseRouteSpec(routeSpec)
			if perr != nil {
				internal.PrintFatalError(cmd.Flags(), perr)
			}
			progress("Dialing pinned %d-hop route to %s...\n", len(fwd), pk)
			err = grpcClient.StreamPingWithRoute(ctx, pk.String(), int32(tries), int32(pcktSize), localRoute, pingTimeout, setupTimeout, fwd, rev, callback)
		} else {
			progress("Dialing ping to %s...\n", pk)
			err = grpcClient.StreamPing(ctx, pk.String(), int32(tries), int32(pcktSize), localRoute, pingTimeout, setupTimeout, callback)
		}
		// Handle errors appropriately
		if ctx.Err() != nil {
			return // canceled by the user
		}
		internal.Catch(cmd.Flags(), err)
		if replies == 0 {
			cmdutil.Exit(1)
		}
	},
}

var testCmd = &cobra.Command{
	Use:   "test",
	Short: "Test the visor with public visors on network",
	Long:  "\n  Creates routes to public visors and measures round-trip latency.",
	Run: func(cmd *cobra.Command, _ []string) {
		pingConfig := visorapi.PingConfig{Tries: tries, PcktSize: pcktSize, PubVisCount: pubVisCount}
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		results, err := rpcClient.TestVisor(pingConfig)
		internal.Catch(cmd.Flags(), err)
		for i, result := range results {
			internal.PrintOutput(cmd.Flags(), result, fmt.Sprintf("Test No. %d\nPK: %s\nMax: %s\nMin: %s\nMean: %s\nStatus: %s\n\n", i+1, result.PK, result.Max, result.Min, result.Mean, result.Status))
		}
	},
}

var stopAllPingsCmd = &cobra.Command{
	Use:   "stop-all",
	Short: "Stop all active ping connections",
	Long: `Stop all active ping connections and clean up their routes.

Use this to clean up orphaned routes from interrupted ping operations.`,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		stopped, errs, err := rpcClient.StopAllPings()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to stop pings: %w", err))
		}

		cmdutil.Printf("Stopped %d ping connections\n", stopped)
		for _, e := range errs {
			cmdutil.Printf("  Warning: %s\n", e)
		}
	},
}
