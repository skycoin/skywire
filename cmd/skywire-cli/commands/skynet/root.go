// Package skynet cmd/skywire-cli/commands/skynet/root.go c4-vis-cli
package skynet

import (
	"bytes"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/routing"
	skynetfwd "github.com/skycoin/skywire/pkg/skynet"
)

const (
	skynetClientBinaryName = "skynet-client"
)

var (
	remotePort      int
	remotePk        string
	localPort       int
	clientAppPort   uint16
	useInternal     bool
	useExternal     bool
	clientName      string // optional custom name for the client instance
	startRoutes     int    // number of parallel skynet mux routes (0/1 = single route)
	startMinHops    int    // minimum-hop constraint (>=2 rejects direct paths)
	startFwdMinHops int    // per-direction forward MinHops override
	startRevMinHops int    // per-direction reverse MinHops override
	startFwdMux     int    // per-direction forward MuxRoutes override
	startRevMux     int    // per-direction reverse MuxRoutes override
	startSpares     int    // spare routes held for leg fail-over (-1 = auto)
	startDirect     bool   // force a direct-transport-only route (create on demand, dial 1-hop)
	startRoutingPol string // per-app routing policy (@file.wasm / preset:<name> / "none")
	startTransport  string // auto, skynet or dmsg
)

func init() {
	RootCmd.PersistentFlags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	RootCmd.AddCommand(
		startCmd,
		stopCmd,
		statusCmd,
		srvCmd,
	)
	startCmd.Flags().StringVarP(&remotePk, "pk", "k", "", "remote server public key")
	startCmd.Flags().IntVarP(&remotePort, "remote", "r", 0, "remote port to forward")
	startCmd.Flags().IntVarP(&localPort, "local", "l", 0, "local port to listen on")
	startCmd.Flags().Uint16Var(&clientAppPort, "port", 0, "routing port for communication between app and visor")
	startCmd.Flags().BoolVar(&useInternal, "internal", false, "force internal launcher")
	startCmd.Flags().BoolVar(&useExternal, "external", false, "force external launcher")
	startCmd.Flags().StringVarP(&clientName, "name", "n", "", "custom name for this client instance (default: skynet-client-<local-port>)")
	startCmd.Flags().IntVar(&startRoutes, "routes", 0, "number of parallel skynet mux routes (0 or 1 = single route)")
	// --mux is the cross-group spelling for the same parallel-route count
	// (`proxy start --mux`). Bound to the same var as --routes; hidden to keep
	// --routes primary on this command. Passing both = last parsed wins.
	startCmd.Flags().IntVar(&startRoutes, "mux", 0, "alias for --routes (parallel route count)")
	startCmd.Flags().MarkHidden("mux") //nolint:errcheck,gosec
	startCmd.Flags().IntVar(&startMinHops, "min-hops", 0, "minimum hops per route (1 allows a direct route, 2 puts one visor in between, 0 uses the visor's setting)")
	startCmd.Flags().IntVar(&startFwdMinHops, "forward-min-hops", 0, "per-direction forward MinHops override (>=2 forces multi-hop on forward only)")
	startCmd.Flags().IntVar(&startRevMinHops, "reverse-min-hops", 0, "per-direction reverse MinHops override (>=2 forces multi-hop on reverse only; combine with low/0 --min-hops for direct-upstream + multi-hop-downstream)")
	startCmd.Flags().IntVar(&startFwdMux, "forward-mux", 0, "per-direction forward MuxRoutes override (>0 sets forward leg count independent of --routes)")
	startCmd.Flags().IntVar(&startRevMux, "reverse-mux", 0, "per-direction reverse MuxRoutes override (download-heavy: --forward-mux 1 --reverse-mux N)")
	startCmd.Flags().IntVar(&startSpares, "spares", -1, "spare routes held for leg fail-over; a dead leg is replaced from them (-1 = 3 with --routes above 1, else 0)")
	startCmd.Flags().BoolVar(&startDirect, "direct", false, "force a direct-transport-only route: create the transport to the server on demand, dial 1-hop over it, bypass the route-finder; self-heals if the transport drops (e.g. server restart). For reliable control-plane forwards like the rsn-pprof resolving-proxy bridge.")
	startCmd.Flags().StringVar(&startRoutingPol, "routing-policy", "", "per-app routing policy for this skynet forward's mesh route: @/path/to/policy.wasm, preset:<name>, or \"none\" to clear (parity with `proxy start --routing-policy`)")
	startCmd.Flags().StringVar(&startTransport, "transport", "", "path to the server: auto tries skynet and sends a connection over dmsg when no skynet route comes up within 5s, skynet uses routes only, dmsg uses dmsg only (default auto, or skynet when a route flag such as --direct or --min-hops is set). The dmsg path needs the server started by skynet srv start with --dmsg, the default")
	startCmd.MarkFlagsMutuallyExclusive("internal", "external")

	stopCmd.Flags().StringVarP(&clientName, "name", "n", "", "name of the client instance to stop")
}

// RootCmd contains skynet commands
var RootCmd = &cobra.Command{
	Use:   "skynet",
	Short: "Skynet port forwarding",
	Long: `Skynet provides port forwarding over the Skywire network.

Client commands connect to remote skynet servers and forward traffic to localhost.
Multiple client instances can run simultaneously with different configurations.
Each instance gets a unique name (e.g., skynet-client-8080, skynet-client-3435).

Server commands (srv) expose local ports over the network.`,
}

var startCmd = &cobra.Command{
	Use:   "start [pk]",
	Short: "Start skynet client to connect to a remote server",
	Long: `Connect to a remote skynet server and forward traffic to a local port.

--transport picks the path to the server. auto, the default, tries a skynet
route and sends a connection over dmsg when no route comes up within 5
seconds, for example when both visors are behind NAT. After a failure it
uses dmsg alone for a minute before it tries skynet again. skynet uses
routes only and dmsg uses dmsg only. When a route flag such as --direct,
--routes or --min-hops is set the default is skynet, since those ask for a
route that dmsg would not give. Either way the server's whitelist applies.
skynet status shows how many connections each path holds.`,
	Example: `  skywire cli skynet start -k <server-pk> -r 8096 -l 8096
  skywire cli skynet start -k <server-pk> -r 8096 -l 8096 --transport dmsg`,
	Run: func(cmd *cobra.Command, args []string) {
		// Accept PK as positional arg or --pk flag
		if remotePk == "" && len(args) > 0 {
			remotePk = args[0]
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		defer rpcClient.Close() //nolint:errcheck,gosec

		// Validate required flags
		if remotePk == "" {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("remote server public key is required (positional arg or --pk flag)"))
		}
		if remotePort <= 0 || remotePort > 65535 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--remote flag must be a valid port (1-65535)"))
		}
		if localPort <= 0 || localPort > 65535 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--local flag must be a valid port (1-65535)"))
		}

		// Generate app name: custom name or skynet-client-<local-port>
		appName := clientName
		if appName == "" {
			appName = fmt.Sprintf("skynet-client-%d", localPort)
		}

		// Check if app exists, add it if not
		_, err = rpcClient.App(appName)
		if err != nil {
			// App not in config - add it automatically
			// appName is unique, binaryName is always "skynet-client"
			if addErr := rpcClient.AddApp(appName, skynetClientBinaryName); addErr != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to add %s app to config: %w", appName, addErr))
			}
		}

		// Configure the app
		arguments := map[string]any{
			"app":      skynetClientBinaryName,
			"--srv":    remotePk,
			"--remote": fmt.Sprintf("%d", remotePort),
			"--local":  fmt.Sprintf("%d", localPort),
		}

		if clientAppPort != 0 {
			arguments["appPort"] = clientAppPort
		}

		// Forward a routing flag whenever the operator EXPLICITLY set it — even to
		// 1 — so a per-app override (e.g. --routes 1 / --min-hops 1 to force a
		// single/direct route out from under a visor-global mux_routes/min_hops>1)
		// actually reaches the app. Unset flags are omitted → the app inherits the
		// visor-global default.
		if cmd.Flags().Changed("routes") || cmd.Flags().Changed("mux") {
			arguments["--routes"] = fmt.Sprintf("%d", startRoutes)
		}

		if cmd.Flags().Changed("min-hops") {
			arguments["--min-hops"] = fmt.Sprintf("%d", startMinHops)
		}

		if cmd.Flags().Changed("forward-min-hops") {
			arguments["--forward-min-hops"] = fmt.Sprintf("%d", startFwdMinHops)
		}

		if cmd.Flags().Changed("reverse-min-hops") {
			arguments["--reverse-min-hops"] = fmt.Sprintf("%d", startRevMinHops)
		}

		if cmd.Flags().Changed("forward-mux") {
			arguments["--forward-mux"] = fmt.Sprintf("%d", startFwdMux)
		}

		if cmd.Flags().Changed("reverse-mux") {
			arguments["--reverse-mux"] = fmt.Sprintf("%d", startRevMux)
		}

		if cmd.Flags().Changed("spares") {
			arguments["--spares"] = fmt.Sprintf("%d", startSpares)
		}

		if cmd.Flags().Changed("transport") {
			if _, err := skynetfwd.ParseTransport(startTransport); err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			arguments["--transport"] = startTransport
		}

		if startDirect {
			arguments["--direct"] = true
		}

		err = rpcClient.DoCustomSetting(appName, arguments)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to configure %s: %w", appName, err))
		}

		// Install the per-app routing policy BEFORE start, so the forward's
		// mesh route is dialed under it (parity with proxy start). Only touch
		// it when the operator passed --routing-policy.
		if cmd.Flags().Changed("routing-policy") {
			if perr := rpcClient.SetAppRoutingPolicy(appName, startRoutingPol); perr != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to set routing policy on %s: %w", appName, perr))
			}
		}

		// Determine launcher mode
		launcherMode := ""
		if useInternal {
			launcherMode = "internal"
		} else if useExternal {
			launcherMode = "external"
		}

		// Start the app
		if launcherMode != "" {
			err = rpcClient.StartAppWithMode(appName, launcherMode)
		} else {
			err = rpcClient.StartApp(appName)
		}
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to start %s: %w", appName, err))
		}

		cmdutil.Printf("Starting %s -> %s:%d -> localhost:%d ", appName, remotePk, remotePort, localPort)

		// Poll for app status until running, errored, or stopped
		for {
			time.Sleep(time.Second)
			cmdutil.Print(".")

			states, err := rpcClient.Apps()
			if err != nil {
				cmdutil.Println()
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to get app status: %w", err))
			}

			for _, state := range states {
				if state.Name == appName {
					switch state.Status {
					case appserver.AppStatusRunning:
						cmdutil.Println("\nRunning!")
						return
					case appserver.AppStatusErrored:
						cmdutil.Printf("\nError: %s\n", state.DetailedStatus)
						cmdutil.Exit(1)
					case appserver.AppStatusStopped:
						if state.DetailedStatus != "" {
							cmdutil.Printf("\nStopped: %s\n", state.DetailedStatus)
						} else {
							cmdutil.Println("\nStopped unexpectedly")
						}
						cmdutil.Exit(1)
					}
					break
				}
			}
		}
	},
}

var stopCmd = &cobra.Command{
	Use:   "stop [name]",
	Short: "Stop a skynet client instance",
	Long: `Stop a skynet client instance by name.

If no name is provided, stops all running skynet client instances.

Examples:
  skywire cli skynet stop skynet-client-8080
  skywire cli skynet stop --name skynet-client-3435
  skywire cli skynet stop  # stops all skynet-client-* clients`,
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		defer rpcClient.Close() //nolint:errcheck,gosec

		// Get name from args or flag
		appName := clientName
		if appName == "" && len(args) > 0 {
			appName = args[0]
		}

		if appName != "" {
			// Stop specific instance
			err = rpcClient.StopApp(appName)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to stop %s: %w", appName, err))
			}
			internal.PrintOutput(cmd.Flags(), "OK", fmt.Sprintf("Skynet client '%s' stopped\n", appName))
		} else {
			// Stop all skynet-client-* clients
			states, err := rpcClient.Apps()
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to get apps: %w", err))
			}

			stopped, failed := 0, 0
			for _, state := range states {
				// Match by Binary so custom-named clients (--name) are
				// included — same fix as the status listing.
				if state.Binary == skynetClientBinaryName && state.Status == appserver.AppStatusRunning {
					if err := rpcClient.StopApp(state.Name); err != nil {
						failed++
						cmdutil.Eprintf("Error: failed to stop %s: %v\n", state.Name, err)
					} else {
						stopped++
						cmdutil.Printf("Stopped %s\n", state.Name)
					}
				}
			}

			if failed > 0 {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to stop %d skynet client(s)", failed))
			}
			if stopped == 0 {
				internal.PrintOutput(cmd.Flags(), "OK", "No running skynet clients found\n")
			} else {
				internal.PrintOutput(cmd.Flags(), "OK", fmt.Sprintf("Stopped %d skynet client(s)\n", stopped))
			}
		}
	},
}

var statusCmd = &cobra.Command{
	Use:   "status [name]",
	Short: "Show skynet client status",
	Long: `Show status of skynet client instances.

If no name is provided, shows all skynet client instances.

Examples:
  skywire cli skynet status
  skywire cli skynet status skynet-client-8080`,
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		defer rpcClient.Close() //nolint:errcheck,gosec

		states, err := rpcClient.Apps()
		internal.Catch(cmd.Flags(), err)

		// Filter name from args
		filterName := ""
		if len(args) > 0 {
			filterName = args[0]
		}

		var b bytes.Buffer
		w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', tabwriter.TabIndent)

		type clientStatus struct {
			Name      string       `json:"name"`
			Status    string       `json:"status"`
			AutoStart bool         `json:"autostart"`
			Port      routing.Port `json:"port"`
			Args      []string     `json:"args,omitempty"`
			Details   string       `json:"details,omitempty"`
			// Connections counts the open connections by network: one per
			// dmsg connection, one per skynet route group (which carries
			// every skynet connection of the forward).
			Connections map[string]int `json:"connections,omitempty"`
		}

		var allStatus []clientStatus
		found := false

		for _, state := range states {
			// Match by Binary field — AddApp sets AppConfig.Binary
			// to the literal binary name regardless of the operator-
			// provided --name. The legacy name-prefix match missed
			// any client started with `cli skynet start --name X`
			// where X doesn't start with "skynet-client-" — so the
			// status listing claimed "No skynet clients configured"
			// while `cli visor app ls` clearly showed a running
			// skynet-client app under the operator's chosen name.
			skynetClient := state.Binary == skynetClientBinaryName
			matchesFilter := filterName == "" || state.Name == filterName

			if skynetClient && matchesFilter {
				found = true
				status := "stopped"
				switch state.Status {
				case appserver.AppStatusRunning:
					status = "running"
				case appserver.AppStatusErrored:
					status = "errored"
				case appserver.AppStatusStarting:
					status = "starting"
				}

				jsonStatus := clientStatus{
					Name:        state.Name,
					Status:      status,
					AutoStart:   state.AutoStart,
					Port:        state.Port,
					Connections: state.ConnectionNetworks,
					Args:        state.Args,
					Details:     state.DetailedStatus,
				}
				allStatus = append(allStatus, jsonStatus)

				_, err = fmt.Fprintf(w, "Name:\t%s\n", state.Name)
				internal.Catch(cmd.Flags(), err)
				_, err = fmt.Fprintf(w, "Status:\t%s\n", status)
				internal.Catch(cmd.Flags(), err)
				_, err = fmt.Fprintf(w, "AutoStart:\t%t\n", state.AutoStart)
				internal.Catch(cmd.Flags(), err)
				_, err = fmt.Fprintf(w, "Port:\t%d\n", state.Port)
				internal.Catch(cmd.Flags(), err)

				// Show connection info from args
				for i, arg := range state.Args {
					if arg == "--srv" && i+1 < len(state.Args) {
						_, err = fmt.Fprintf(w, "Server:\t%s\n", state.Args[i+1])
						internal.Catch(cmd.Flags(), err)
					}
					if arg == "--remote" && i+1 < len(state.Args) {
						_, err = fmt.Fprintf(w, "RemotePort:\t%s\n", state.Args[i+1])
						internal.Catch(cmd.Flags(), err)
					}
					if arg == "--transport" && i+1 < len(state.Args) {
						_, err = fmt.Fprintf(w, "Transport:\t%s\n", state.Args[i+1])
						internal.Catch(cmd.Flags(), err)
					}
					if arg == "--local" && i+1 < len(state.Args) {
						_, err = fmt.Fprintf(w, "LocalPort:\t%s\n", state.Args[i+1])
						internal.Catch(cmd.Flags(), err)
					}
				}

				if state.DetailedStatus != "" {
					_, err = fmt.Fprintf(w, "Details:\t%s\n", state.DetailedStatus)
					internal.Catch(cmd.Flags(), err)
				}
				if status == "running" {
					_, err = fmt.Fprintf(w, "Paths:\t%d skynet route group(s), %d dmsg connection(s)\n",
						state.ConnectionNetworks["skynet"], state.ConnectionNetworks["dmsg"])
					internal.Catch(cmd.Flags(), err)
				}
				_, _ = fmt.Fprintln(w, "---") //nolint:errcheck
			}
		}

		if !found {
			if filterName != "" {
				internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintf("Skynet client '%s' not found\n", filterName))
			} else {
				internal.PrintOutput(cmd.Flags(), nil, "No skynet clients configured\n")
			}
			return
		}

		internal.Catch(cmd.Flags(), w.Flush())
		internal.PrintOutput(cmd.Flags(), allStatus, b.String())
	},
}
