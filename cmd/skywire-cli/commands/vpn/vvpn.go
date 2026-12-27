// Package clivpn cmd/skywire-cli/commands/vpn/vvpn.go c4-vis-cli
package clivpn

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/bitfield/script"
	"github.com/blang/semver/v4"
	"github.com/spf13/cobra"
	"github.com/tidwall/pretty"

	pterm "github.com/skycoin/skywire/cmd/skywire-cli/cliutil/pterm"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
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
	)
	startCmd.Flags().StringVarP(&pk, "pk", "k", "", "server public key")
	startCmd.Flags().StringVar(&geoipURL, "geoip", deployment.Prod.GeoIP, "geoip service URL queried through the tunnel to confirm the VPN changed the exit IP")
	startCmd.Flags().IntVarP(&startingTimeout, "timeout", "t", 0, "starting timeout value in second")
	startCmd.Flags().BoolVar(&useInternal, "internal", false, "force internal launcher")
	startCmd.Flags().BoolVar(&useExternal, "external", false, "force external launcher")
	startCmd.MarkFlagsMutuallyExclusive("internal", "external")
	startCmd.Flags().BoolVar(&existingTpOnly, "existing-tp", false, "only use existing transports, don't create new ones")
	startCmd.Flags().BoolVar(&forceLocalRoutes, "local-route", false, "calculate routes locally instead of using route finder")
	startCmd.Flags().BoolVar(&hostTunnel, "host", false, "browser visor: put the tunnel on the computer through the host bridge, which needs the rights a native vpn-client has")
	startCmd.Flags().BoolVarP(&startVerbose, "verbose", "v", false, "stream the visor's logs scoped to vpn-client (app stdout + tagged router/mux/setup events); ctrl+c stops the vpn and exits")
	startCmd.Flags().StringVar(&startVerboseLevel, "verbose-level", "debug", "minimum log level when --verbose is set: trace|debug|info|warn|error")
	startCmd.Flags().StringVar(&startRoutingPolicy, "routing-policy", "", "per-app routing policy: @/path/to/policy.star or @/path/to/policy.wasm (\"\" or \"none\" clears any previously-installed override)")
}

var startCmd = &cobra.Command{
	Use:   "start [pk]",
	Short: "Start the VPN for a remote server",
	Run: func(cmd *cobra.Command, args []string) {
		// Accept PK as positional arg or --pk flag
		if pk == "" && len(args) > 0 {
			pk = args[0]
		}
		if pk == "" {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("server public key is required (positional arg or --pk flag)"))
		}
		err := pubkey.Set(pk)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		//connect to RPC
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}

		if cmd.Flags().Changed("host") {
			if err := setVPNHostArg(rpcClient, hostTunnel); err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
		}

		launcherMode := ""
		if useInternal {
			launcherMode = "internal"
		} else if useExternal {
			launcherMode = "external"
		}

		tCtx, tCtxCancel, started := clirpc.StartingContext(startingTimeout)
		ctx, cancel := cmdutil.SignalContext(tCtx, logging.Discard())

		// The route limits are for this dial, but the visor has only one setting for all.
		restoreRoutes, err := limitRoutes(clirpc.NewReconnector(cmd.Flags(), rpcClient), existingTpOnly, forceLocalRoutes)
		fail := func(err error) {
			if err != nil {
				restoreRoutes()
				internal.PrintFatalError(cmd.Flags(), err)
			}
		}
		fail(err)
		killed := make(chan struct{})
		go func() {
			<-ctx.Done()
			cancel()
			tCtxCancel()
			if startVerbose {
				return // let the main goroutine exit gracefully
			}
			restoreRoutes()
			rpcClient.KillApp("vpn-client") //nolint:errcheck,gosec
			cmdutil.Print("\nStopped!")
			close(killed)
			cmdutil.Exit(1)
		}()

		// --verbose opens the log stream before the client starts, to capture startup entries.
		var verboseStream *clirpc.VerboseStream
		if startVerbose {
			vs, err := clirpc.OpenVerbose(ctx, clirpc.AddrOfRun(), clirpc.VerboseFilter{
				AppName: stateName,
				Level:   startVerboseLevel,
			})
			fail(err)
			verboseStream = vs
			if err := vs.WaitSubscribed(ctx, 2*time.Second); err != nil && ctx.Err() != nil {
				vs.Close()
				restoreRoutes()
				cmdutil.Exit(1)
			}
		}

		// Install the routing policy before the app starts, so its first dial uses it.
		// "" or "none" clears an earlier override.
		if cmd.Flags().Changed("routing-policy") {
			fail(rpcClient.SetAppRoutingPolicy(stateName, startRoutingPolicy))
		}
		fail(rpcClient.StartVPNClientWithMode(pubkey, launcherMode))
		if !startVerbose {
			internal.PrintOutput(cmd.Flags(), nil, "Starting.")
		}

		startProcess := true
		appReachedRunning := false
		for startProcess {
			select {
			case <-time.After(time.Second * 1):
			case <-ctx.Done():
				startProcess = false
				continue
			}
			if !startVerbose {
				internal.PrintOutput(cmd.Flags(), nil, ".")
			}
			states, err := rpcClient.Apps()
			fail(err)

			type output struct {
				CurrentIP string `json:"current_ip,omitempty"`
				AppError  string `json:"app_error,omitempty"`
			}

			for _, state := range states {
				if state.Name == stateName {
					if vpnDialed(state) {
						startProcess = false
						appReachedRunning = true
						started()
						if !startVerbose {
							internal.PrintOutput(cmd.Flags(), nil, fmt.Sprintln("\nRunning!"))
						}
						// Query geoip through the VPN to confirm the exit IP changed. The visor's embedded
						// database cannot test the exit path.
						ip, err := fetchGeoIPAddr(geoipURL)
						out := output{
							CurrentIP: ip,
						}
						if err == nil {
							internal.PrintOutput(cmd.Flags(), out, fmt.Sprintf("Your current IP: %s\n", ip))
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
						reason := clirpc.AppEndReason(state)
						internal.PrintOutput(cmd.Flags(), output{AppError: reason}, fmt.Sprintln("Stopped! "+reason))
					}
				}
			}
		}

		// The goroutine above stops the app, and the command must not end first.
		if !startVerbose && ctx.Err() != nil {
			<-killed
			cmdutil.Exit(1)
		}

		// --verbose: stay in the foreground, streaming logs until the
		// user hits ctrl+c or the app ends.
		if startVerbose {
			if appReachedRunning {
				cmdutil.Eprintln("--- vpn running; streaming logs (ctrl+c to stop) ---")
				if ended := clirpc.AppEnded(ctx, rpcClient, stateName, 2*time.Second); ended != nil {
					cmdutil.Eprintln(ended)
				}
			}
			if ctx.Err() != nil {
				cmdutil.Eprintln("stopping app...")
				if err := rpcClient.StopApp(stateName); err != nil {
					cmdutil.Eprintf("stop app: %v\n", err)
				}
			}
			if verboseStream != nil {
				verboseStream.Close()
			}
		}
		restoreRoutes()
		if !appReachedRunning {
			cmdutil.Exit(1)
		}
	},
}

// vpnDialed reports whether the client is past its first dial. The status
// Running alone comes before it.
func vpnDialed(state *appserver.AppState) bool {
	return state.Status == appserver.AppStatusRunning &&
		state.DetailedStatus != appserver.AppDetailedStatusStarting &&
		state.DetailedStatus != appserver.AppDetailedStatusVPNConnecting
}

// limitRoutes sets the visor's route limits that were asked for. restore puts
// the old values back, once, and is valid also with an error.
func limitRoutes(link *clirpc.Reconnector, existingOnly, localRoutes bool) (restore func(), err error) {
	if !existingOnly && !localRoutes {
		return func() {}, nil
	}
	var before visorapi.RouterSettings
	if err := link.Call(func(c visorapi.API) (err error) {
		before, err = c.GetRouterSettings()
		return err
	}); err != nil {
		return func() {}, fmt.Errorf("failed to read the route settings: %w", err)
	}
	routeOpts := clirpc.RoutingSessionOpts{}
	old := clirpc.RoutingSessionOpts{}
	if existingOnly {
		routeOpts.ExistingTP, old.ExistingTP = &existingOnly, &before.ExistingTPOnly
	}
	if localRoutes {
		routeOpts.LocalRoute, old.LocalRoute = &localRoutes, &before.ForceLocalRoutes
	}
	restore = sync.OnceFunc(func() {
		err := link.Call(func(c visorapi.API) error { return clirpc.ApplyRoutingSession(c, old) })
		if err != nil {
			cmdutil.Eprintf("Warning: could not restore the route settings: %v\n", err)
		}
	})
	return restore, link.Call(func(c visorapi.API) error { return clirpc.ApplyRoutingSession(c, routeOpts) })
}

var stopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the " + serviceType + " client",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		internal.Catch(cmd.Flags(), rpcClient.StopVPNClient(stateName))
		internal.PrintOutput(cmd.Flags(), "OK", fmt.Sprintln("OK"))
	},
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "VPN client status",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		states, err := rpcClient.Apps()
		internal.Catch(cmd.Flags(), err)

		var b bytes.Buffer
		w := tabwriter.NewWriter(&b, 0, 0, 5, ' ', tabwriter.TabIndent)
		internal.Catch(cmd.Flags(), err)
		type appState struct {
			Status string `json:"status"`
		}
		var jsonAppStatus appState
		for _, state := range states {
			if state.Name == stateName {

				status := "stopped"
				if state.Status == appserver.AppStatusRunning {
					status = "running"
				}
				if state.Status == appserver.AppStatusErrored {
					status = "errored"
				}
				jsonAppStatus = appState{
					Status: status,
				}
				_, err = fmt.Fprintf(w, "%s\n", status)
				internal.Catch(cmd.Flags(), err)
			}
		}
		internal.Catch(cmd.Flags(), w.Flush())
		internal.PrintOutput(cmd.Flags(), jsonAppStatus, b.String())
	},
}

var (
	serverPort       = skyenv.VPNServerPort
	serverPortString = fmt.Sprintf("%v", serverPort)
)

func init() {
	dep := getDeployment()

	listCmd.Flags().StringVarP(&sdURL, "sdurl", "a", dep.ServiceDiscovery, "service discovery url")
	listCmd.Flags().StringVarP(&utURL, "uturl", "w", dep.TransportDiscovery, "TPD-integrated uptime tracker url")
	listCmd.Flags().BoolVarP(&rawData, "raw", "r", false, "pretty print json data")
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
	clirpc.RegisterFetchFlags(listCmd)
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

// fetchGeoIPAddr does an HTTP GET to the geoip URL and returns the reported
// public IP. Used by `vpn start` to confirm the VPN actually rerouted traffic.
func fetchGeoIPAddr(url string) (string, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var r struct {
		IP string `json:"ip_address"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", err
	}
	return r.IP, nil
}

// setVPNHostArg adds or removes --host in the vpn-client's args, leaving
// the others as they are.
func setVPNHostArg(rpcClient visorapi.API, on bool) error {
	apps, err := rpcClient.Apps()
	if err != nil {
		return err
	}
	for _, a := range apps {
		if a.Name != stateName {
			continue
		}
		args := make([]string, 0, len(a.Args)+1)
		for _, arg := range a.Args {
			if arg != "--host" && arg != "--host=true" && arg != "--host=false" {
				args = append(args, arg)
			}
		}
		if on {
			args = append(args, "--host")
		}
		return rpcClient.SetAppArgs(stateName, args)
	}
	return fmt.Errorf("no %s app in the visor config", stateName)
}
