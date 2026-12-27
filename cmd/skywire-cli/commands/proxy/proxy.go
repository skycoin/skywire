// Package skysocksc cmd/skywire-cli/commands/proxy/proxy.go c4-vis-cli
package skysocksc

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bitfield/script"
	"github.com/blang/semver/v4"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tidwall/pretty"

	pterm "github.com/skycoin/skywire/cmd/skywire-cli/cliutil/pterm"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	services "github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func init() {
	RootCmd.PersistentFlags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	RootCmd.AddCommand(
		startCmd,
		stopCmd,
		statusCmd,
		listCmd,
		testCmd,
	)
	startCmd.Flags().StringVarP(&pk, "pk", "k", "", "server public key")
	startCmd.Flags().StringVarP(&addr, "addr", "a", skyenv.SkysocksClientAddr, "address of proxy for use")
	startCmd.Flags().StringVarP(&clientName, "name", "n", "", "name of skysocks client")
	startCmd.Flags().IntVarP(&startingTimeout, "timeout", "t", 0, "timeout for starting proxy")
	startCmd.Flags().StringVar(&httpAddr, "http", "", "address for http proxy")
	startCmd.Flags().Uint16Var(&appPort, "port", 0, "routing port for communication between proxy (skysocks) and visor")
	startCmd.Flags().BoolVar(&useInternal, "internal", false, "force internal launcher")
	startCmd.Flags().BoolVar(&useExternal, "external", false, "force external launcher")
	startCmd.MarkFlagsMutuallyExclusive("internal", "external")
	startCmd.Flags().BoolVar(&existingTpOnly, "existing-tp", false, "only use existing transports, don't create new ones")
	startCmd.Flags().BoolVar(&forceLocalRoutes, "local-route", false, "calculate routes locally instead of using route finder")
	// No --mux or --routes on purpose. Legs are shaped after start with `proxy mux set` or `mux
	// auto`.
	startCmd.Flags().StringVar(&muxMode, "mux-mode", "auto", "mux weight distribution mode: auto (latency-based) or equal (round-robin)")
	startCmd.Flags().Uint16Var(&minHops, "min-hops", 1, "minimum routing hops for this session (1=no minimum). Set on the visor before app start; rolled back is not automatic — restart visor or re-run with --min-hops=1 to revert.")
	startCmd.Flags().IntVar(&startRangePort, "range-port", 80, "destination port the transparent range-splitter treats as plaintext HTTP (default 80; set to a bench origin's port to split it across --tunnels)")
	startCmd.Flags().IntVar(&startRangeChunkKiB, "range-chunk-kib", 4096, "bytes per range request of the transparent range-splitter, in KiB (smaller chunks balance a download across tunnels of unequal speed at the cost of one request round trip per chunk)")
	startCmd.Flags().IntVar(&startRangeConcurrency, "range-concurrency", 8, "concurrent range requests per split download")
	startCmd.Flags().IntVar(&startTunnels, "tunnels", skyenv.SkysocksClientTunnels, "number of independent tunnels (route group + noise + yamux each) to stripe browser connections across. The default 2 AGGREGATES bandwidth: the second tunnel is dialed on the BEST-RANKED unused route — of the routes whose first hop no earlier tunnel holds, the one whose first-hop transport has the lowest measured latency (unmeasured ranked last) — so their throughputs sum. 1 = a single tunnel over the AppDirect shortcut (no route group). Shape the legs within each tunnel after start with `proxy mux set --rg <port>` / `mux auto --rg <port>`, where <port> is the group's own port as `proxy mux info` prints it (desc.dst_port) — every tunnel shares one src_port, so only that port names a single tunnel. Not combinable with --route, which pins a single group.")
	startCmd.Flags().IntVar(&startStandbyPool, "standby-pool", skyenv.SkysocksClientStandbyPool, "maximum tunnels held open to the exit INCLUDING the active --tunnels. Everything beyond the active set is held in STANDBY: dialed, kept alive and measured on the same 5s ping, carrying no streams — so a tunnel that dies is replaced by a route that already exists instead of one set up from scratch (8-9s through the setup node). The pool fills setup.fill_inflight tunnels at a time (those dials leave as ONE batched setup request where the setup node supports it), each required to leave over a first hop no tunnel already held occupies until setup.first_hop_filter_max are held, after which a reused first hop with a distinct intermediate is allowed; it stops either at this ceiling or the moment the router has no disjoint route left; a dial that merely FAILS is retried in bounded rounds, and a tunnel death re-arms the fill. A first hop is any transport this visor holds, so on a well-connected visor the ceiling is what stops it (the campaign rig had 124 free candidates left at the eighth dial) and this number is a bound on setup-node load, not a measurement of the topology. 0 = hold only the active tunnels; -1 (the default) = AUTO: one tunnel per disjoint route to the exit (one intermediate each, plus the direct transports), up to the live knob pool.size_cap. Roles show as role=active/standby in `proxy mux info` and as tunnel_role in `visor state --select mux_route_groups`.")
	startCmd.Flags().StringVar(&startRoute, "route", "", "pin explicit route(s) chosen by you instead of the route finder: a JSON file of {forward,reverse} hop pairs ('cli route calc <exit> --count N --json' shape). Once the proxy is up its mux legs are reconciled to these — each pinned route is added as a leg and any AUX auto legs are pruned. The auto primary leg is pruned too (the router re-homes the primary), so the session runs on the pinned routes alone. One pair = one pinned route; N pairs = N disjoint legs. Tip: 'route calc --source tps' avoids stale-transport install failures. Implies a routed dial (no AppDirect shortcut) so the session has a route group to pin. Pins ONE group, so it cannot be combined with --tunnels >1 — start those, then pin each with `proxy mux set --rg <port>`.")
	startCmd.Flags().BoolVarP(&startVerbose, "verbose", "v", false, "stream the visor's logs scoped to this app's session (app stdout + tagged router/mux/setup events); ctrl+c stops the proxy and exits")
	startCmd.Flags().StringVar(&startVerboseLevel, "verbose-level", "debug", "minimum log level when --verbose is set: trace|debug|info|warn|error")
	startCmd.Flags().BoolVar(&reconnect, "reconnect", true, "in-process reconnect on route-group collapse: proxy keeps re-dialing with backoff instead of dropping the SOCKS5 listener; --reconnect=false restores exit-on-failure")
	startCmd.Flags().StringVar(&startRoutingPolicy, "routing-policy", "", "per-app routing policy: @/path/to/policy.star, @/path/to/policy.wasm, or preset:<name> (\"\" or \"none\" clears any previously-installed override)")
	startCmd.Flags().BoolVar(&startDirect, "direct", false, "force a DIRECT-transport-only route to the exit: create the transport on demand if none exists, dial 1-hop (bypassing the route-finder + setup node), and self-heal when the transport drops. Bypasses the routing policy and the adaptive mux entirely — the point is a single, stable, policy-free direct leg. Mutually exclusive with --routing-policy, --route, --min-hops>1 and --tunnels>1 (all of which ask for the multi-hop/overlay path --direct exists to avoid); any per-app policy is cleared.")
	// --direct excludes overlay and multi-leg flags. Cobra checks the pairs, and Run checks
	// --tunnels and --min-hops above 1.
	startCmd.MarkFlagsMutuallyExclusive("direct", "routing-policy")
	startCmd.MarkFlagsMutuallyExclusive("direct", "route")
	stopCmd.Flags().BoolVar(&allClients, "all", false, "stop all skysocks clients")
	stopCmd.Flags().StringVarP(&clientName, "name", "n", "", "name of the skysocks client to stop")
	dep := getDeployment()

	// test command flags
	testCmd.Flags().StringVarP(&testURL, "url", "u", dep.GeoIP, "URL to fetch through proxy for testing")
	testCmd.Flags().IntVarP(&testTimeout, "timeout", "t", 10, "timeout in seconds for HTTP request (route setup has separate 30s timeout)")
	testCmd.Flags().IntVarP(&testBatchSize, "batch", "b", 1, "number of proxies to test (1=sequential/stable, >1=parallel/experimental)")
	testCmd.Flags().BoolVarP(&testOnlyWithTp, "transport", "p", false, "only test proxies that have an existing transport")
	testCmd.Flags().BoolVarP(&testVerbose, "verbose", "v", false, "verbose output")
	testCmd.Flags().StringVarP(&sdURL, "sdurl", "a", dep.ServiceDiscovery, "service discovery url")
	testCmd.Flags().StringVarP(&utURL, "uturl", "w", dep.TransportDiscovery, "TPD-integrated uptime tracker url")
	testCmd.Flags().StringVar(&cacheDirSD, "cds", cacheDirPath(dep.ServiceDiscovery), "SD cache dir (\"\" to disable)")
	testCmd.Flags().StringVar(&cacheDirUT, "cdu", cacheDirPath(dep.TransportDiscovery), "UT cache dir (\"\" to disable)")
	testCmd.Flags().IntVarP(&cacheFilesAge, "cfa", "m", 5, "update cache files if older than n minutes")
	testCmd.Flags().StringVarP(&country, "country", "k", "", "filter proxies by country code")
	testCmd.Flags().BoolVarP(&testConnectOnly, "connect", "c", false, "connect only mode: add transports without HTTP testing")
	testCmd.Flags().StringVarP(&testVersion, "version", "V", "", "filter proxies by version (empty to skip)")
	testCmd.Flags().BoolVar(&forceLocalRoutes, "local-route", false, "calculate routes locally instead of using route finder")
	testCmd.Flags().BoolVar(&existingTpOnly, "existing-tp", false, "only use existing transports, don't create new ones")
	testCmd.Flags().StringVarP(&pk, "pk", "s", "", "test a specific proxy server by public key")
	testCmd.Flags().StringVar(&viaVisor, "via", "", "test 2-hop routes via specified visor (queries TPD for its transports)")
	testCmd.Flags().IntVar(&testDelay, "delay", 0, "delay in ms between dispatching tests (0=auto: 500ms for batch>1, 0 for batch=1)")
}

// applyRoutingPolicy sets the per-app policy before start so the first dial uses it, only if
// --routing-policy was passed. "" or "none" clears it.
func applyRoutingPolicy(cmd *cobra.Command, rpcClient visorapi.API, clientName string) {
	// --direct wins over policy, so clear any installed policy that would fight the direct dial.
	if startDirect {
		internal.Catch(cmd.Flags(), rpcClient.SetAppRoutingPolicy(clientName, "none"))
		return
	}
	if !cmd.Flags().Changed("routing-policy") {
		return
	}
	internal.Catch(cmd.Flags(), rpcClient.SetAppRoutingPolicy(clientName, startRoutingPolicy))
}

// effectiveTunnels narrows an unset --tunnels (default 2) to 1 for --direct and --route. The
// caller rejects an explicit value above 1.
func effectiveTunnels(tunnels int, explicit, direct bool, route string) int {
	if !explicit && (direct || route != "") {
		return 1
	}
	return tunnels
}

// startFlagsIgnored lists the given flags that only apply to a new server key.
func startFlagsIgnored(flags *pflag.FlagSet) []string {
	var ignored []string
	for _, name := range []string{"addr", "http", "tunnels", "standby-pool", "range-port", "range-chunk-kib", "range-concurrency", "reconnect", "direct", "port"} {
		if flags.Changed(name) {
			ignored = append(ignored, "--"+name)
		}
	}
	return ignored
}

var startCmd = &cobra.Command{
	Use:   "start [pk]",
	Short: "Start the proxy client",
	Run: func(cmd *cobra.Command, args []string) {
		// Accept PK as positional arg or --pk flag
		if pk == "" && len(args) > 0 {
			pk = args[0]
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		defer rpcClient.Close() //nolint:errcheck,gosec

		if pk != "" {
			if err := pubkey.Set(pk); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("server public key: %w", err))
			}
		} else if ignored := startFlagsIgnored(cmd.Flags()); len(ignored) > 0 {
			cmdutil.Eprintf("warning: no server key given, so the stored settings are used and %s has no effect\n", strings.Join(ignored, ", "))
		}

		// Always set existing-tp and local-route to the flag values, since they persist in the visor
		// and a later start would inherit them. Resolve tunnels first.
		startTunnels = effectiveTunnels(startTunnels, cmd.Flags().Changed("tunnels"), startDirect, startRoute)

		// Cobra cannot reject --direct with more than one hop, leg or tunnel, so do it here. Then
		// pin one route so the adaptive mux cannot grow standbys.
		if startDirect {
			if cmd.Flags().Changed("min-hops") && minHops > 1 {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--direct is a 1-hop route; it cannot be combined with --min-hops %d", minHops))
			}
			if startTunnels > 1 {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--direct is a single route; it cannot be combined with --tunnels %d", startTunnels))
			}
			minHops = 1
		}

		// --route pins the legs of one route group, so reject --tunnels >1 up front.
		if startRoute != "" && startTunnels > 1 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf(
				"--route pins one route group's legs; it cannot be combined with --tunnels %d. "+
					"Start the tunnels, then pin each one: proxy mux set --rg <port from 'mux info'> --legs <file> --prune",
				startTunnels))
		}

		// stop possible running proxy before start it again
		if clientName != "" {
			rpcClient.StopApp(clientName) //nolint:errcheck,gosec
		} else {
			clientName = defaultClientName
			rpcClient.StopApp(clientName) //nolint:errcheck,gosec
		}

		routeOpts := clirpc.RoutingSessionOpts{
			ExistingTP: &existingTpOnly,
			LocalRoute: &forceLocalRoutes,
			MuxMode:    &muxMode,
		}
		// For --direct pin mux=1 so the adaptive engine does not fight it.
		if cmd.Flags().Changed("min-hops") || startDirect {
			routeOpts.MinHops = &minHops
		}
		if err := clirpc.ApplyRoutingSession(rpcClient, routeOpts); err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		// In --verbose mode Run returns instead of calling cmdutil.Exit(1), so the streamer flushes
		// and the deferred closes run.
		tCtx, tCtxCancel, started := clirpc.StartingContext(startingTimeout)
		ctx, cancel := cmdutil.SignalContext(tCtx, logging.Discard())
		killed := make(chan struct{})
		go func() {
			<-ctx.Done()
			cancel()
			tCtxCancel()
			if startVerbose {
				return // let the main goroutine exit gracefully
			}
			rpcClient.KillApp(clientName) //nolint:errcheck,gosec
			cmdutil.Print("\nStopped!")
			close(killed)
			cmdutil.Exit(1)
		}()

		// Open the log stream before StartAppWithMode to capture startup entries.
		var verboseStream *clirpc.VerboseStream
		if startVerbose {
			if clientName == "" {
				clientName = defaultClientName
			}
			vs, err := clirpc.OpenVerbose(ctx, clirpc.AddrOfRun(), clirpc.VerboseFilter{
				AppName: clientName,
				Level:   startVerboseLevel,
			})
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			verboseStream = vs
			// Wait for the subscription, or StartAppWithMode races it and early logs are lost.
			if err := vs.WaitSubscribed(ctx, 2*time.Second); err != nil && ctx.Err() != nil {
				vs.Close()
				cmdutil.Exit(1)
			}
		}

		if pk != "" {
			arguments := map[string]any{}
			arguments["app"] = "skysocks-client"

			arguments["--srv"] = pubkey.String()

			arguments["--addr"] = addr

			// Always pass --tunnels, since the app's default is 2 and omitting it would undo an explicit
			// 1 (docs/mux_aggregation_rfc.md).
			arguments["--tunnels"] = fmt.Sprintf("%d", startTunnels)
			// Always pass --standby-pool, or the app's default would replace an explicit 0.
			arguments["--standby-pool"] = fmt.Sprintf("%d", startStandbyPool)
			if startRangePort > 0 && startRangePort != 80 {
				arguments["--range-port"] = fmt.Sprintf("%d", startRangePort)
			}
			if startRangeChunkKiB > 0 && startRangeChunkKiB != 4096 {
				arguments["--range-chunk-kib"] = fmt.Sprintf("%d", startRangeChunkKiB)
			}
			if startRangeConcurrency > 0 && startRangeConcurrency != 8 {
				arguments["--range-concurrency"] = fmt.Sprintf("%d", startRangeConcurrency)
			}

			if httpAddr != "" {
				arguments["--http"] = httpAddr
			}

			// The valueless --reconnect arg makes the app retry in process and keep the SOCKS5 listener.
			arguments["--reconnect"] = reconnect

			// --direct dials the exit over a direct transport only, via EnsureDirectTransport. It is a
			// valueless arg, like --reconnect.
			if startDirect {
				arguments["--direct"] = true
			}

			// --route needs a route group, so --routed skips the AppDirect shortcut that builds none.
			if startRoute != "" {
				arguments["--routed"] = true
			}

			if clientName == "" {
				clientName = defaultClientName
			}

			if appPort != 0 {
				arguments["appPort"] = appPort
			}

			_, err = rpcClient.App(clientName)
			if err == nil {
				err = rpcClient.DoCustomSetting(clientName, arguments)
				if err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Error occurs during set args to custom skysocks client. error: %s", err))
				}
			} else {
				// Use "skysocks-client" binary for internal launch (default),
				// "skywire" binary for external launch (--external flag)
				binaryName := "skysocks-client"
				if useExternal {
					binaryName = "skywire"
				}
				err = rpcClient.AddApp(clientName, binaryName)
				if err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Error during add new app. error: %s", err))
				}
				err = rpcClient.DoCustomSetting(clientName, arguments)
				if err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Error occurs during set args to custom skysocks client. error: %s", err))
				}
			}
			applyRoutingPolicy(cmd, rpcClient, clientName)
			internal.Catch(cmd.Flags(), rpcClient.StartAppWithMode(clientName, getLauncherMode()))
			if !startVerbose {
				internal.PrintOutput(cmd.Flags(), nil, "Starting.")
			}
		} else {
			if clientName == "" {
				clientName = defaultClientName
			}
			applyRoutingPolicy(cmd, rpcClient, clientName)
			internal.Catch(cmd.Flags(), rpcClient.StartAppWithMode(clientName, getLauncherMode()))
			if !startVerbose {
				internal.PrintOutput(cmd.Flags(), nil, "Starting.")
			}
		}

		startProcess := true
		appReachedRunning := false
		for startProcess {
			// Watch ctx while sleeping, or ctrl+c in --verbose mode leaves the loop spinning.
			select {
			case <-time.After(time.Second * 1):
			case <-ctx.Done():
				startProcess = false
				// Fall through to one last status check so the --verbose teardown sees appReachedRunning.
			}
			if !startVerbose {
				internal.PrintOutput(cmd.Flags(), nil, ".")
			}
			states, err := rpcClient.Apps()
			internal.Catch(cmd.Flags(), err)

			type output struct {
				AppError string `json:"app_error,omitempty"`
			}

			for _, state := range states {
				// Match clientName, or `proxy start -n <name>` would watch the default client.
				if state.Name == clientName {
					// Status is Running once the process lives, so treat a "Starting" DetailedStatus as not yet
					// ready. Apps with no detailed status graduate on Status.
					if proxyDialed(state) {
						startProcess = false
						appReachedRunning = true
						started()
						if !startVerbose {
							internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintln("\nRunning!"))
						}
					}
					if state.Status == appserver.AppStatusErrored {
						startProcess = false
						out := output{
							AppError: state.DetailedStatus,
						}
						leader := "\n"
						if startVerbose {
							leader = ""
						}
						internal.PrintOutput(cmd.Flags(), out, fmt.Sprintln(leader+"Error! > "+state.DetailedStatus))
					}
					if state.Status == appserver.AppStatusStopped {
						startProcess = false
						// Brief wait to let error propagate from proc cleanup
						time.Sleep(500 * time.Millisecond)
						// Re-fetch to get the error if it was set after stop
						if updatedState, err := rpcClient.App(clientName); err == nil && updatedState != nil {
							state = updatedState
						}
						errMsg := clirpc.AppEndReason(state)
						out := output{
							AppError: errMsg,
						}
						leader := "\n"
						if startVerbose {
							leader = ""
						}
						internal.PrintOutput(cmd.Flags(), out, fmt.Sprintln(leader+"Stopped! "+errMsg))
					}
				}
			}
		}

		// The goroutine above stops the app, and the command must not end first.
		if !startVerbose && ctx.Err() != nil {
			<-killed
			cmdutil.Exit(1)
		}

		// --route reconciles the app's legs to exactly the given routes, pruning the auto route.
		if appReachedRunning && startRoute != "" {
			targets, rErr := readRoutePairs(startRoute)
			if rErr != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--route: %w", rErr))
			}
			// pinRoutes waits for the slow leg setup within a bound and fails if the pinned leg is not
			// on the group, since a pin is not advisory.
			res, pErr := pinRoutes(rpcClient, clientName, targets, routePinBudget, cmdutil.Stderr())
			if pErr != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--route: %w", pErr))
			}
			if !startVerbose {
				cmdutil.Printf("route pinned: %d leg(s) added, %d pruned, %d already present\n",
					len(res.added), len(res.removed), res.existing)
			}
		}

		// ctrl+c in --verbose mode leaves cleanup to this goroutine, so stop the app explicitly
		// here.
		if startVerbose && !appReachedRunning && ctx.Err() != nil {
			cmdutil.Eprintln("canceled during startup; stopping app...")
			if err := rpcClient.StopApp(clientName); err != nil {
				cmdutil.Eprintf("stop app: %v\n", err)
			}
		}
		if !appReachedRunning {
			if verboseStream != nil {
				verboseStream.Close()
			}
			cmdutil.Exit(1)
		}

		// --verbose streams logs until ctrl+c or the app exits, so watch the app status too.
		if startVerbose {
			cmdutil.Eprintln("--- app running; streaming logs (ctrl+c to stop) ---")
			if ended := clirpc.AppEnded(ctx, rpcClient, clientName, 2*time.Second); ended != nil {
				cmdutil.Eprintln(ended)
			} else {
				cmdutil.Eprintln("stopping app...")
				if err := rpcClient.StopApp(clientName); err != nil {
					cmdutil.Eprintf("stop app: %v\n", err)
				}
			}
			if verboseStream != nil {
				verboseStream.Close()
			}
		}
	},
}

var stopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the proxy client",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		defer rpcClient.Close() //nolint:errcheck,gosec
		if allClients && clientName != "" {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("cannot use both --all and --name flag in together"))
		}
		if !allClients && clientName == "" {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("you should use one of flags, --all or --name"))
		}
		if allClients {
			internal.Catch(cmd.Flags(), rpcClient.StopSkysocksClients())
			internal.PrintOutput(cmd.Flags(), "all skysocks client stopped", fmt.Sprintln("all skysocks clients stopped"))
			return
		}
		internal.Catch(cmd.Flags(), rpcClient.StopApp(clientName))
		if left := awaitNoRouteGroups(rpcClient, clientName); left > 0 {
			cmdutil.Eprintf("warning: %d route group(s) still registered for app=%s after %s; see 'proxy mux info'\n",
				left, clientName, stopRouteGroupWait)
		}
		internal.PrintOutput(cmd.Flags(), fmt.Sprintf("skysocks client %s stopped", clientName), fmt.Sprintf("skysocks client %s stopped\n", clientName))
	},
}

// stopRouteGroupWait bounds how long `proxy stop` waits for zero route groups, covering the
// close handshake with the peer.
const stopRouteGroupWait = 5 * time.Second

// awaitNoRouteGroups waits for app's route groups to go and returns how many remain. A
// leftover one makes the next `proxy start --route` abort.
func awaitNoRouteGroups(rpcClient visorapi.API, app string) int {
	deadline := time.Now().Add(stopRouteGroupWait)
	left := 0
	for {
		rgs, err := rpcClient.RouteGroupMuxInfo(app)
		if err != nil {
			return 0 // the query itself failed; nothing to report on
		}
		left = len(rgs)
		if left == 0 || !time.Now().Before(deadline) {
			return left
		}
		time.Sleep(200 * time.Millisecond)
	}
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Proxy client status",
	Run: func(cmd *cobra.Command, _ []string) {
		//TODO: check status of multiple clients
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		defer rpcClient.Close() //nolint:errcheck,gosec
		states, err := rpcClient.Apps()
		internal.Catch(cmd.Flags(), err)

		var b bytes.Buffer
		w := tabwriter.NewWriter(&b, 0, 0, 5, ' ', tabwriter.TabIndent)
		internal.Catch(cmd.Flags(), err)
		type appState struct {
			Name      string              `json:"name"`
			Status    string              `json:"status"`
			AutoStart bool                `json:"autostart"`
			Args      []string            `json:"args"`
			AppPort   routing.Port        `json:"app_port"`
			Route     []muxRouteGroupInfo `json:"route,omitempty"`
			Direct    []directStreamInfo  `json:"direct,omitempty"`
			// PinnedExit is set only when the running exit differs from the one the config pinned.
			PinnedExit string `json:"pinned_exit,omitempty"`
		}
		var jsonAppStatus []appState
		_, err = fmt.Fprintf(w, "---- All Proxy List -----------------------------------------------------\n\n")
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error on fmt.Fprintf: %w", err))
		}
		for _, state := range states {
			if !proxyStatusListed(state.Name, state.AppConfig.Args) {
				continue
			}
			status := "stopped"
			if state.Status == appserver.AppStatusRunning {
				status = "running"
			}
			if state.Status == appserver.AppStatusErrored {
				status = "errored"
			}
			var tmpAddr string
			var tmpSrv string
			for idx, arg := range state.Args {
				if idx+1 == len(state.Args) {
					break // a flag at the end has no value
				}
				if arg == "--srv" {
					tmpSrv = state.Args[idx+1]
				}
				if arg == "--addr" {
					// Prepend the loopback host only to a bare ":port" --addr, not to host:port.
					if strings.HasPrefix(state.Args[idx+1], ":") {
						tmpAddr = "127.0.0.1" + state.Args[idx+1]
					} else {
						tmpAddr = state.Args[idx+1]
					}
				}
			}
			// Show a running client's route groups, so one can tell whose route is whose.
			var route []muxRouteGroupInfo
			var direct []directStreamInfo
			if status == "running" {
				route = fetchProxyRoute(rpcClient, state.Name)
				// A shortcut dial builds no route group, so ask the direct path what it carries.
				if len(route) == 0 {
					direct = fetchProxyDirect(rpcClient, state.Name)
				}
			}
			// Show the config's pinned exit only when it differs from the active --srv.
			pinned := ""
			srvDisplay := tmpSrv
			if state.PinnedExit != "" && state.PinnedExit != tmpSrv {
				pinned = state.PinnedExit
				srvDisplay = fmt.Sprintf("%s (pinned: %s)", tmpSrv, pinned)
			} else if state.AutoExit != "" && state.AutoExit == tmpSrv {
				srvDisplay = tmpSrv + " (random live exit chosen by the visor)"
			}
			jsonAppStatus = append(jsonAppStatus, appState{
				Name:       state.Name,
				Status:     status,
				AutoStart:  state.AutoStart,
				Args:       state.Args,
				AppPort:    state.Port,
				Route:      route,
				Direct:     direct,
				PinnedExit: pinned,
			})
			_, err = fmt.Fprintf(w, "Name: %s\nStatus: %s\nServer: %s\nAddress: %s\nAppPort: %d\nAutoStart: %t\n%s\n", state.Name, status, srvDisplay, tmpAddr, state.Port, state.AutoStart, renderProxyRoute(route, direct))
			internal.Catch(cmd.Flags(), err)
		}
		_, err = fmt.Fprintf(w, "-------------------------------------------------------------------------\n")
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error on fmt.Fprintf: %w", err))
		}
		internal.Catch(cmd.Flags(), w.Flush())
		internal.PrintOutput(cmd.Flags(), jsonAppStatus, b.String())
	},
}

// fetchProxyRoute returns the app's route groups as in `proxy mux info`. It returns nil on
// error, as a proxy still dialing has none.
func fetchProxyRoute(rpcClient visorapi.API, appName string) []muxRouteGroupInfo {
	infos, err := rpcClient.RouteGroupMuxInfo(appName)
	if err != nil {
		return nil
	}
	raw, err := json.Marshal(infos)
	if err != nil {
		return nil
	}
	var rgs []muxRouteGroupInfo
	if err := json.Unmarshal(raw, &rgs); err != nil {
		return nil
	}
	return rgs
}

// directStreamInfo mirrors transport.VStreamInfo over the JSON contract, the
// same way muxRouteGroupInfo mirrors the route-group shape.
type directStreamInfo struct {
	AppName   string `json:"app_name,omitempty"`
	RemotePK  string `json:"remote_pk"`
	TpID      string `json:"transport_id"`
	StreamID  uint64 `json:"stream_id"`
	SentBytes uint64 `json:"sent_bytes"`
	RecvBytes uint64 `json:"recv_bytes"`
	UptimeMS  int64  `json:"uptime_ms"`
}

// fetchProxyDirect returns the app's live 0-hop streams, used when there is no route group,
// as after an AppDirectMux dial.
func fetchProxyDirect(rpcClient visorapi.API, appName string) []directStreamInfo {
	infos, err := rpcClient.AppDirectStreams(appName)
	if err != nil || len(infos) == 0 {
		return nil
	}
	out := make([]directStreamInfo, 0, len(infos))
	for _, s := range infos {
		out = append(out, directStreamInfo{
			AppName:   s.AppName,
			RemotePK:  s.RemotePK.String(),
			TpID:      s.TpID.String(),
			StreamID:  s.StreamID,
			SentBytes: s.SentBytes,
			RecvBytes: s.RecvBytes,
			UptimeMS:  s.UptimeMS,
		})
	}
	return out
}

// renderProxyRoute formats route groups for `proxy status`, flagging single-leg ones with no
// failover. With no group it shows the direct path.
func renderProxyRoute(rgs []muxRouteGroupInfo, direct []directStreamInfo) string {
	if len(rgs) == 0 {
		return renderProxyDirect(direct)
	}
	var sb strings.Builder
	for i, rg := range rgs {
		plural := "legs"
		if len(rg.Legs) == 1 {
			plural = "leg"
		}
		fmt.Fprintf(&sb, "Route: %d %s to %s  (rg %d)", len(rg.Legs), plural, rg.farEnd(), rg.Desc.DstPort)
		if role := rg.roleLabel(); role != "" {
			fmt.Fprintf(&sb, " [%s]", role)
		}
		slices.SortStableFunc(rg.Legs, func(x, y muxLegInfo) int {
			return cmp.Compare(x.Index, y.Index)
		})
		for _, leg := range rg.Legs {
			lat := ""
			if leg.LatencyMS > 0 {
				lat = fmt.Sprintf(" %.0fms", leg.LatencyMS)
			}
			fmt.Fprintf(&sb, "  [%d] %s→%s%s", leg.Index, leg.TpType, leg.RemotePK, lat)
		}
		if len(rg.Legs) == 1 && rg.carriesTraffic() {
			sb.WriteString("  (single leg — no failover; grow with `proxy mux set`)")
		}
		if i < len(rgs)-1 {
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

var (
	serverPort       = skyenv.SkysocksPort
	serverPortString = fmt.Sprintf("%v", serverPort)
)

func init() {
	dep := getDeployment()

	listCmd.Flags().StringVarP(&sdURL, "sdurl", "a", dep.ServiceDiscovery, "service discovery url")
	listCmd.Flags().StringVarP(&utURL, "uturl", "w", dep.TransportDiscovery, "TPD-integrated uptime tracker url")
	listCmd.Flags().BoolVarP(&rawData, "raw", "r", false, "print raw json data")
	listCmd.Flags().BoolVarP(&noFilterOnline, "noton", "o", false, "do not filter by online status in UT")
	listCmd.Flags().StringVar(&cacheDirSD, "cds", cacheDirPath(dep.ServiceDiscovery), "SD cache dir (\"\" to disable)")
	listCmd.Flags().StringVar(&cacheDirUT, "cdu", cacheDirPath(dep.TransportDiscovery), "UT cache dir (\"\" to disable)")
	listCmd.Flags().IntVarP(&cacheFilesAge, "cfa", "m", 5, "update cache files if older than n minutes")
	listCmd.Flags().StringVarP(&pk, "pk", "k", "", "check "+serviceType+" service discovery for public key")
	listCmd.Flags().StringVarP(&country, "country", "c", "", "filter by country code")
	listCmd.Flags().StringVarP(&version, "version", "v", "", "filter by version")
	listCmd.Flags().StringVar(&minVersion, "minv", "", "filter by minimum version (>=)")
	listCmd.Flags().StringVar(&maxVersion, "maxv", "", "filter by maximum version (<=)")
	listCmd.Flags().BoolVar(&showOffline, "offline", false, "show only offline servers (red)")
	listCmd.Flags().BoolVarP(&stats, "stats", "s", false, "return only a count of the results")
	listCmd.Flags().BoolVar(&jsonOutput, internal.JSONString, false, "print output in json")
}

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List servers",
	Long:  fmt.Sprintf("List %v servers from service discovery\n%v/api/services?type=%v\n%v/api/services?type=%v&country=US\n\nSet cache dir to \"\" to avoid using cache files\ndefault virtual port of servers: %v", serviceType, getDeployment().ServiceDiscovery, serviceType, getDeployment().ServiceDiscovery, serviceType, serverPort),
	Run: func(cmd *cobra.Command, _ []string) {
		// Build full URLs
		sdFullURL := sdURL + "/api/services?type=" + serviceType
		utFullURL := clirpc.IntegratedUptimeURLDays(utURL, 1)

		// --- Fetch SD ---
		sds, err := clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDirSD, sdFullURL), sdFullURL, cacheFilesAge)
		internal.Catch(cmd.Flags(), err)
		fetchUptimes := func() string {
			uts, err := clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDirUT, utFullURL), utFullURL, cacheFilesAge)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("uptime tracker: %w (--noton lists without the online status)", err))
			}
			return uts
		}
		if rawData {
			script.Echo(string(pretty.Color(pretty.Pretty([]byte(sds)), nil))).Stdout() //nolint:errcheck,gosec
			return
		}

		// --- If JSON output requested ---
		if jsonOutput {
			filter := internal.ServiceFilter{PK: pk, Country: country, Version: version, MinVersion: minVersion, MaxVersion: maxVersion}
			list, err := filter.Matching(sds)
			internal.Catch(cmd.Flags(), err)
			// The plain list has always held the offline servers too.
			if showOffline || (stats && !noFilterOnline) {
				list, err = internal.ServicesByStatus(list, fetchUptimes(), !showOffline)
				internal.Catch(cmd.Flags(), err)
			}
			if stats {
				internal.PrintOutput(cmd.Flags(), struct {
					Count int `json:"count"`
				}{len(list)}, "")
				return
			}
			internal.PrintOutput(cmd.Flags(), list, "")
			return
		}

		// --- Lookup by PK ---
		if pk != "" {
			jsonOut, err := script.Echo(sds).
				JQ(`map(select(.address == "` + pk + `:` + serverPortString + `"))`).Bytes()
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error: %w", err))
			}
			script.Echo(string(pretty.Color(pretty.Pretty(jsonOut), nil))).Stdout() //nolint:errcheck,gosec
			return
		}

		// Parse minVersion if specified
		var minVer semver.Version
		if minVersion != "" {
			var err error
			minVer, err = semver.ParseTolerant(minVersion)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid minimum version %q: %w", minVersion, err))
			}
		}

		// Parse maxVersion if specified
		var maxVer semver.Version
		if maxVersion != "" {
			var err error
			maxVer, err = semver.ParseTolerant(maxVersion)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid maximum version %q: %w", maxVersion, err))
			}
		}

		// Helper to check if version meets minimum requirement
		meetsMinVersion := func(ver string) bool {
			if minVersion == "" {
				return true
			}
			v, err := semver.ParseTolerant(ver)
			if err != nil {
				return false
			}
			return v.GTE(minVer)
		}

		// Helper to check if version meets maximum requirement
		meetsMaxVersion := func(ver string) bool {
			if maxVersion == "" {
				return true
			}
			v, err := semver.ParseTolerant(ver)
			if err != nil {
				return false
			}
			return v.LTE(maxVer)
		}

		// --- Show only offline servers ---
		if showOffline {
			uts := fetchUptimes()

			// Parse SD and UT data
			var sdEntries []services.Service
			json.Unmarshal([]byte(sds), &sdEntries) //nolint:errcheck,gosec

			type utEntry struct {
				PK string `json:"pk"`
				On bool   `json:"on"`
			}
			var utEntries []utEntry
			json.Unmarshal([]byte(uts), &utEntries) //nolint:errcheck,gosec

			// Build online set
			onlinePKs := make(map[string]bool)
			for _, ut := range utEntries {
				if ut.On {
					onlinePKs[ut.PK] = true
				}
			}

			// Filter and print offline entries
			count := 0
			for _, svc := range sdEntries {
				addrParts := strings.Split(svc.Addr.String(), ":")
				if len(addrParts) < 1 {
					continue
				}
				pkStr := addrParts[0]

				// Skip if online
				if onlinePKs[pkStr] {
					continue
				}

				// Apply country filter
				if country != "" && (svc.Geo == nil || svc.Geo.Country != country) {
					continue
				}

				// Apply version filter
				if version != "" && svc.Version != version {
					continue
				}

				// Apply minVersion filter
				if !meetsMinVersion(svc.Version) {
					continue
				}

				// Apply maxVersion filter
				if !meetsMaxVersion(svc.Version) {
					continue
				}

				count++
				if !stats {
					countryCode := ""
					if svc.Geo != nil {
						countryCode = svc.Geo.Country
					}
					cmdutil.Println(pterm.Red(fmt.Sprintf("%s %s %s", pkStr, countryCode, svc.Version)))
				}
			}

			if stats {
				cmdutil.Printf("%d\n", count)
			}
			return
		}

		// --- No filtering case ---
		if noFilterOnline {
			// Parse SD data for minVersion/maxVersion filtering
			if minVersion != "" || maxVersion != "" {
				var sdEntries []services.Service
				json.Unmarshal([]byte(sds), &sdEntries) //nolint:errcheck,gosec

				count := 0
				for _, svc := range sdEntries {
					addrParts := strings.Split(svc.Addr.String(), ":")
					if len(addrParts) < 1 {
						continue
					}
					pkStr := addrParts[0]

					// Apply country filter
					if country != "" && (svc.Geo == nil || svc.Geo.Country != country) {
						continue
					}

					// Apply version filter
					if version != "" && svc.Version != version {
						continue
					}

					// Apply minVersion filter
					if !meetsMinVersion(svc.Version) {
						continue
					}

					// Apply maxVersion filter
					if !meetsMaxVersion(svc.Version) {
						continue
					}

					count++
					if !stats {
						countryCode := ""
						if svc.Geo != nil {
							countryCode = svc.Geo.Country
						}
						cmdutil.Printf("%s %s %s\n", pkStr, countryCode, svc.Version)
					}
				}

				if stats {
					cmdutil.Printf("%d\n", count)
				}
				return
			}

			sdJQ := `.[]`
			if country != "" {
				sdJQ += ` | select(.geo.country == "` + country + `")`
			}
			if version != "" {
				sdJQ += ` | select(.version == "` + version + `")`
			}
			sdJQ += ` | "\(.address | split(":")[0]) \(.geo.country) \(.version)"`

			if stats {
				count, err := script.Echo(sds).JQ(sdJQ).Replace(`"`, "").CountLines()
				if err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error: %w", err))
				}
				script.Echo(fmt.Sprintf("%v\n", count)).Stdout() //nolint:errcheck,gosec
				return
			}
			script.Echo(sds).JQ(sdJQ).Replace(`"`, "").Stdout() //nolint:errcheck,gosec
			return
		}

		// --- Filtering by online status ---
		uts := fetchUptimes()

		// Use Go-based filtering when minVersion or maxVersion is specified (jq can't do semver comparison)
		if minVersion != "" || maxVersion != "" {
			var sdEntries []services.Service
			json.Unmarshal([]byte(sds), &sdEntries) //nolint:errcheck,gosec

			type utEntry struct {
				PK string `json:"pk"`
				On bool   `json:"on"`
			}
			var utEntries []utEntry
			json.Unmarshal([]byte(uts), &utEntries) //nolint:errcheck,gosec

			// Build online set
			onlinePKs := make(map[string]bool)
			for _, ut := range utEntries {
				if ut.On {
					onlinePKs[ut.PK] = true
				}
			}

			count := 0
			for _, svc := range sdEntries {
				addrParts := strings.Split(svc.Addr.String(), ":")
				if len(addrParts) < 1 {
					continue
				}
				pkStr := addrParts[0]

				// Skip if offline
				if !onlinePKs[pkStr] {
					continue
				}

				// Apply country filter
				if country != "" && (svc.Geo == nil || svc.Geo.Country != country) {
					continue
				}

				// Apply version filter
				if version != "" && svc.Version != version {
					continue
				}

				// Apply minVersion filter
				if !meetsMinVersion(svc.Version) {
					continue
				}

				// Apply maxVersion filter
				if !meetsMaxVersion(svc.Version) {
					continue
				}

				count++
				if !stats {
					countryCode := ""
					if svc.Geo != nil {
						countryCode = svc.Geo.Country
					}
					cmdutil.Printf("%s %s %s\n", pkStr, countryCode, svc.Version)
				}
			}

			if stats {
				cmdutil.Printf("%d\n", count)
			}
			return
		}

		joinedJSON := fmt.Sprintf(`{"sd": %s, "ut": %s}`, sds, uts)

		// Build jq filter with optional country and version conditions
		countryCond := ""
		if country != "" {
			countryCond = ` | select(.geo.country == "` + country + `")`
		}
		versionCond := ""
		if version != "" {
			versionCond = ` | select(.version == "` + version + `")`
		}

		jqFilter := `
		[ .ut[] | select(.on) | .pk ] as $online
		| .sd[]
		| select((.address | split(":")[0]) as $pk | $pk | IN($online[]))` + countryCond + versionCond + `
		| "\((.address | split(":")[0])) \(.geo.country) \(.version)"
		`

		if stats {
			count, err := script.Echo(joinedJSON).JQ(jqFilter).Replace(`"`, "").CountLines()
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error: %w", err))
			}
			script.Echo(fmt.Sprintf("%v\n", count)).Stdout() //nolint:errcheck,gosec
			return
		}

		script.Echo(joinedJSON).JQ(jqFilter).Replace(`"`, "").Stdout() //nolint:errcheck,gosec
	},
}

func getLauncherMode() string {
	if useInternal {
		return "internal"
	} else if useExternal {
		return "external"
	}
	return ""
}

// ProxyTestResult holds the result of testing a single proxy
type ProxyTestResult struct {
	PublicKey    string  `json:"public_key"`
	Country      string  `json:"country,omitempty"`
	Version      string  `json:"version,omitempty"`
	Direct       bool    `json:"has_transport"`
	Connected    bool    `json:"connected,omitempty"`
	Success      bool    `json:"success"`
	Latency      float64 `json:"latency_ms,omitempty"`
	Bandwidth    float64 `json:"bandwidth_kbps,omitempty"`
	ProxyIP      string  `json:"proxy_ip,omitempty"`
	ProxyCountry string  `json:"proxy_country,omitempty"`
	ProxyCity    string  `json:"proxy_city,omitempty"`
	Response     string  `json:"response,omitempty"`
	Error        string  `json:"error,omitempty"`
	ViaVisor     string  `json:"via_visor,omitempty"`
}

var testCmd = &cobra.Command{
	Use:   "test",
	Short: "Test proxy servers from service discovery",
	Long: `Fetch proxy servers from service discovery and test connectivity.
For each proxy, check if visor has a transport to it, then attempt to
make an HTTP request through the proxy to verify it's working.

With --connect flag, connects to all online proxies (adds transports)
without HTTP testing. Use --version to filter by visor version.

Results show which proxies are reachable and their response latency.`,
	Run: func(cmd *cobra.Command, _ []string) {
		proxyTestRun(cmd)
	},
}

// proxyTestMetrics holds the results of a proxy test
type proxyTestMetrics struct {
	latencyMs     float64
	bandwidthKbps float64
	proxyIP       string
	proxyCountry  string
	proxyCity     string
	response      string
	err           error
}

// readAllWithLimit reads up to maxBytes from the reader
func readAllWithLimit(r interface{ Read([]byte) (int, error) }, maxBytes int) []byte {
	buf := make([]byte, maxBytes)
	totalRead := 0
	for totalRead < maxBytes {
		n, err := r.Read(buf[totalRead:])
		totalRead += n
		if err != nil {
			break // EOF or error
		}
	}
	return buf[:totalRead]
}

// extractGeoInfo tries to extract IP address and geolocation from the response
func extractGeoInfo(response string) (ip, country, city string) {
	response = strings.TrimSpace(response)

	// Check if it's a plain IP address (v4 or v6)
	if parsedIP := net.ParseIP(response); parsedIP != nil {
		return response, "", ""
	}

	// Accept the JSON formats of ip.skycoin.com, httpbin and ipinfo.io.
	type geoResponse struct {
		// ip.skycoin.com format
		IPAddress   string `json:"ip_address"`
		CountryCode string `json:"country_code"`
		CountryName string `json:"country_name"`
		CityName    string `json:"city_name"`
		// ipinfo.io / generic format
		IP      string `json:"ip"`
		Country string `json:"country"`
		City    string `json:"city"`
		// httpbin format
		Origin string `json:"origin"`
	}

	var geoResp geoResponse
	if err := json.Unmarshal([]byte(response), &geoResp); err == nil {
		// Extract IP
		if geoResp.IPAddress != "" {
			ip = geoResp.IPAddress
		} else if geoResp.IP != "" {
			ip = geoResp.IP
		} else if geoResp.Origin != "" {
			// Origin might have multiple IPs separated by comma
			parts := strings.Split(geoResp.Origin, ",")
			ip = strings.TrimSpace(parts[0])
		}

		// Extract country (prefer code for brevity)
		if geoResp.CountryCode != "" {
			country = geoResp.CountryCode
		} else if geoResp.Country != "" {
			country = geoResp.Country
		}

		// Extract city
		if geoResp.CityName != "" {
			city = geoResp.CityName
		} else if geoResp.City != "" {
			city = geoResp.City
		}
	}

	return ip, country, city
}

// renderProxyDirect shows the peer and transport of a proxy's 0-hop streams, so a working
// shortcut session does not look broken.
func renderProxyDirect(direct []directStreamInfo) string {
	if len(direct) == 0 {
		return "Route: (no active route group)"
	}
	var sb strings.Builder
	sb.WriteString("Route: direct (0-hop, no route group)")
	for _, s := range direct {
		sb.WriteString(fmt.Sprintf("\n  → %s over transport %s", s.RemotePK, s.TpID))
		sb.WriteString(fmt.Sprintf("\n    sent %s, recv %s, up %s",
			humanBytes(s.SentBytes), humanBytes(s.RecvBytes),
			(time.Duration(s.UptimeMS) * time.Millisecond).Round(time.Second)))
	}
	return sb.String()
}

// proxyStatusListed reports whether an app is a proxy client, by name or by args running the
// skysocks-client binary. A browser visor's args have no binary token.
func proxyStatusListed(name string, args []string) bool {
	return name == binaryName || slices.Contains(args, binaryName)
}

// roleLabel names a route group that is not carrying traffic: a pooled standby
// tunnel, a snubbed one, or the router's leg reserve. Active groups get no label.
func (rg muxRouteGroupInfo) roleLabel() string {
	if rg.LegReserve {
		return "leg reserve"
	}
	if rg.TunnelRole == "active" {
		return ""
	}
	return rg.TunnelRole
}

// carriesTraffic reports whether the group serves streams now, which is when a
// single leg means no failover. Visors older than tunnel_role send no role.
func (rg muxRouteGroupInfo) carriesTraffic() bool {
	return rg.roleLabel() == ""
}
