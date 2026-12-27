// Package clitp cmd/skywire-cli/commands/tp/tp.go c4-vis-cli
package clitp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	pterm "github.com/skycoin/skywire/cmd/skywire-cli/cliutil/pterm"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/cmd/skywire-cli/cliutil/livetui"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout/clitp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	filterTypes      []string
	filterPubKeys    []string
	showLogs         bool
	showMore         bool
	bwDays           int
	showInactive     bool
	logger           = logging.MustGetLogger("skywire-cli")
	tpTypes          bool
	showStats        bool
	utURL            string
	sdURL            string
	listRemoteVisors []string
	listSkynetVisors []string
	tpLive           bool
	// RootCmd is tpCmd
	RootCmd = tpCmd
)

func init() {
	tpCmd.Flags().SortFlags = false
	addTpCmd.Flags().SortFlags = false
	rmTpCmd.Flags().SortFlags = false
	discTpCmd.Flags().SortFlags = false
	treeCmd.Flags().SortFlags = false
	vizCmd.Flags().SortFlags = false
	autoCmd.Flags().SortFlags = false
	metricsCmd.Flags().SortFlags = false
	tpCmd.AddCommand(
		addTpCmd,
		rmTpCmd,
		discTpCmd,
		treeCmd,
		visorListCmd,
		vizCmd,
		autoCmd,
		publicCmd,
		metricsCmd,
	)
	tpCmd.Flags().StringSliceVarP(&filterTypes, "types", "t", filterTypes, "show transport(s) type(s) comma-separated")
	tpCmd.Flags().StringSliceVarP(&filterPubKeys, "pks", "p", filterPubKeys, "show transport(s) for public key(s) comma-separated")
	tpCmd.Flags().BoolVarP(&showLogs, "logs", "l", true, "show transport logs")
	tpCmd.Flags().BoolVarP(&showMore, "more", "m", false, "show more info")
	tpCmd.Flags().IntVarP(&bwDays, "bw", "b", 0, "show bandwidth usage for last N days (0 = disabled)")
	tpCmd.Flags().BoolVar(&showInactive, "inactive", false, "show bandwidth for inactive transports (requires --bw)")
	tpCmd.Flags().StringVar(&cacheFileUT, "cfu", os.TempDir()+"/ut.json", "UT cache file location.")
	tpCmd.Flags().StringVar(&cacheFileSDProxy, "cfsp", os.TempDir()+"/proxysd.json", "SD cache file location")
	tpCmd.Flags().StringVar(&cacheFileSDVPN, "cfsv", os.TempDir()+"/vpnsd.json", "SD cache file location")
	tpCmd.Flags().StringVar(&cacheFileSDVisor, "cfsvisor", os.TempDir()+"/visorsd.json", "SD cache file location")
	// --cfa was previously only registered on `tp tree`, so `tp -m`
	// ran with cacheFilesAge=0. clicache.Fresh treats that as
	// "always stale" (time.Since(...) > 0 is always true), which
	// meant every `tp -m` invocation refetched UT/SD from scratch
	// and got whatever the online-state filter flipped to on that
	// call. Default of 5m matches `tp tree`.
	tpCmd.Flags().IntVarP(&cacheFilesAge, "cfa", "c", 5, "use cached service-discovery/UT data if younger than N minutes")
	tpCmd.Flags().StringVarP(&sdURL, "sdurl", "a", deployment.Prod.ServiceDiscovery, "service discovery url")
	tpCmd.Flags().StringVarP(&utURL, "uturl", "w", deployment.Prod.TransportDiscovery, "uptime tracker url (TPD integrated)")
	tpCmd.Flags().StringVarP(&tpID, "id", "i", "", "display transport matching ID")
	tpCmd.Flags().BoolVarP(&tpTypes, "tptypes", "u", false, "display transport types used by the local visor")
	tpCmd.Flags().BoolVarP(&showStats, "stats", "s", false, "show transport statistics (count by type, unique visors)")
	tpCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	tpCmd.Flags().StringSliceVar(&listRemoteVisors, "remote", nil, "list transports on remote visor(s) via TPS (comma-separated PKs)")
	tpCmd.Flags().StringSliceVar(&listSkynetVisors, "skynet", nil, "list the transports remote visor(s) sign and serve, fetched over skywire transports (comma-separated PKs)")
	tpCmd.Flags().BoolVarP(&tpLive, "live", "L", false, "live-refresh mode (TUI, 1s tick); shows transport bandwidth/latency updating in place. Skips --more service-disc fetches per tick; not compatible with --remote/--id/--tptypes")
	tpCmd.Flags().BoolVarP(&showLink, "link", "k", false, "show carrier link stats: smoothed RTT, packet loss (stcpr, squicr) and congestion window")
}

// RootCmd contains commands that interact with the skywire-visor
var tpCmd = &cobra.Command{
	Use:   "tp",
	Short: "View and manage transports",
	Long: `Display and manage transports of the LOCAL visor.

	Transports are bidirectional communication protocols used between two
	Skywire Visors (or Transport Edges). Each Transport is a unique 16-byte
	UUID (the Transport ID) with a Transport Type identifying its
	implementation. Types: stcp stcpr sudph dmsg squicr webrtc swsr swtr

	This command has four distinct transport views:
	  tp                      LOCAL visor's live transports (this command)
	  tp --remote <pk>        a REMOTE visor's live transports, via the
	                          Transport Setup Node (see also 'tps list')
	  tp --skynet <pk>        the list a REMOTE visor signs and serves, read
	                          over a skywire transport to it
	  tp all / tp tpd-stats   the whole-network view registered in the
	                          Transport Discovery (TPD)

	--more/-m enriches rows with version/country/service info (extra fetches).
	--live/-L is an interactive TUI and requires a TTY.
`,
	Run: func(cmd *cobra.Command, _ []string) {
		// --live: watch view of the default transport
		// listing. Slim renderer — no --more service-disc fetches per
		// tick (too expensive) and bandwidth comes straight from each
		// tick's Transports() RPC (the tp.Log fields). Branch early so
		// we don't waste work on incompatible flags.
		if tpLive {
			if len(listRemoteVisors) > 0 || len(listSkynetVisors) > 0 || tpTypes || showStats || tpID != "" {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--live cannot be combined with --remote/--skynet/--tptypes/--stats/--id"))
			}
			refresh, err := clirpc.LiveRender(cmd.Flags(), renderTransportListLive)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			err = livetui.Run(refresh, livetui.Options{
				Title:    "skywire cli tp",
				Interval: time.Second,
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			return
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		if len(listSkynetVisors) > 0 {
			if len(listRemoteVisors) > 0 {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--skynet and --remote are different sources; use one"))
			}
			listSkynetTransports(cmd, rpcClient, listSkynetVisors)
			return
		}

		// Handle --remote flag: list transports on remote visor(s) via TPS
		if len(listRemoteVisors) > 0 {
			jsonOut, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck

			// Parse all target PKs
			var targetPKs []cipher.PubKey
			for _, pkStr := range listRemoteVisors {
				var pk cipher.PubKey
				if err := pk.Set(pkStr); err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid public key %q: %w", pkStr, err))
				}
				targetPKs = append(targetPKs, pk)
			}

			// Check if embedded TPS is running - if so, use only embedded TPS
			// If embedded TPS is not running, use external TPS nodes
			tpsStatus, tpsStatusErr := rpcClient.TPSStatus()
			useEmbeddedTPS := tpsStatusErr == nil && tpsStatus != nil && tpsStatus.Enabled

			// Get TPS nodes once (for external TPS fallback)
			var tpsNodes []cipher.PubKey
			var tpsNodesErr error

			// Process and print results with streaming output
			type remoteResult struct {
				TargetPK   cipher.PubKey
				Transports []visorapi.TPSTransportResponse
				Error      string
			}
			var allResults []remoteResult // for JSON output

			for i, targetPK := range targetPKs {
				var tpsTransports []visorapi.TPSTransportResponse
				var tpErr error

				if useEmbeddedTPS {
					// Use embedded TPS only - if it fails, don't try external nodes
					tpsTransports, tpErr = rpcClient.TPSGetTransports(targetPK)
				} else {
					// Embedded TPS not running - use external TPS nodes
					// Lazily get TPS nodes on first use
					if tpsNodes == nil && tpsNodesErr == nil {
						tpsNodes, tpsNodesErr = rpcClient.GetTransportSetupNodesSorted()
					}

					if tpsNodesErr != nil || len(tpsNodes) == 0 {
						result := remoteResult{TargetPK: targetPK, Error: "no TPS nodes available"}
						allResults = append(allResults, result)
						if !jsonOut {
							cmdutil.Printf("[%d/%d] %s (error: %s)\n", i+1, len(targetPKs), targetPK.String(), result.Error)
						}
						continue
					}

					// Try each TPS node (already sorted by health, healthy first)
					tpErr = errNoSetupNode
					for _, tpsPK := range tpsNodes {
						logger.Debugf("Trying TPS node %s for target %s", tpsPK.String(), targetPK.String())

						// Health check
						if err := rpcClient.TPSExternalHealthCheck(tpsPK); err != nil {
							logger.WithError(err).Debugf("TPS %s health check failed", tpsPK.String())
							continue
						}

						// Try to get transports via this TPS
						tpsTransports, tpErr = rpcClient.TPSExternalGetTransports(tpsPK, targetPK)
						if tpErr == nil {
							logger.Debugf("Got transports from %s via TPS %s", targetPK.String(), tpsPK.String())
							break
						}
						logger.WithError(tpErr).Debugf("TPS %s failed to get transports for %s", tpsPK.String(), targetPK.String())
					}
				}

				var result remoteResult
				if tpErr != nil {
					result = remoteResult{TargetPK: targetPK, Error: tpErr.Error()}
				} else {
					result = remoteResult{TargetPK: targetPK, Transports: tpsTransports}
				}
				allResults = append(allResults, result)

				// Stream output immediately (non-JSON mode)
				if !jsonOut {
					if result.Error != "" {
						cmdutil.Printf("[%d/%d] %s (error: %s)\n", i+1, len(targetPKs), targetPK.String(), result.Error)
					} else {
						cmdutil.Printf("[%d/%d] %s (%d transports)\n", i+1, len(targetPKs), targetPK.String(), len(result.Transports))
						if len(result.Transports) > 0 {
							var b bytes.Buffer
							w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', tabwriter.TabIndent)
							fmt.Fprintln(w, "  type\tid\tlocal\tremote") //nolint:errcheck
							for _, tp := range result.Transports {
								fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", tp.Type, tp.ID, tp.Local, tp.Remote) //nolint:errcheck
							}
							w.Flush() //nolint:errcheck,gosec
							cmdutil.Print(b.String())
						}
					}
				}
			}

			// Print JSON output at the end if requested
			if jsonOut {
				internal.PrintOutput(cmd.Flags(), allResults, "")
			}
			for _, result := range allResults {
				if result.Error != "" {
					cmdutil.Exit(1)
				}
			}
			return
		}

		if tpTypes {
			types, err := rpcClient.TransportTypes()
			internal.Catch(cmd.Flags(), err)
			internal.PrintOutput(cmd.Flags(), types, fmt.Sprintln(strings.Join(types, "\n")))
			return
		}

		if showStats {
			transports, err := rpcClient.Transports(filterTypes, nil, false)
			internal.Catch(cmd.Flags(), err)

			// Direction is from the local visor's perspective: a transport is
			// "outgoing" when this visor dialed it (Initiator) and "incoming"
			// when it accepted the remote's dial. Both edges are counted per
			// type plus grand totals, and unique remote visors.
			byType := make(map[string]*typeStat)
			uniqueVisors := make(map[cipher.PubKey]struct{})
			var totalIn, totalOut int
			for _, tp := range transports {
				ts := byType[string(tp.Type)]
				if ts == nil {
					ts = &typeStat{}
					byType[string(tp.Type)] = ts
				}
				ts.Total++
				if tp.Initiator {
					ts.Outgoing++
					totalOut++
				} else {
					ts.Incoming++
					totalIn++
				}
				uniqueVisors[tp.Remote] = struct{}{}
			}

			stats := statsOutput{
				Total:        len(transports),
				Incoming:     totalIn,
				Outgoing:     totalOut,
				UniqueVisors: len(uniqueVisors),
				ByType:       byType,
			}

			// in=green (inbound), out=cyan (outbound); fixed-width padding is
			// applied INSIDE the color call so the SGR escapes stay zero-width
			// and the columns line up.
			inC := func(n int) string { return pterm.Green(fmt.Sprintf("%-7d", n)) }
			outC := func(n int) string { return pterm.Cyan(fmt.Sprintf("%-7d", n)) }

			var b strings.Builder
			fmt.Fprintf(&b, "Total transports:  %d  (%s in, %s out)\n",
				stats.Total, pterm.Green(fmt.Sprint(totalIn)), pterm.Cyan(fmt.Sprint(totalOut)))
			fmt.Fprintf(&b, "Unique visors:     %d\n\n", stats.UniqueVisors)
			fmt.Fprintf(&b, "  %-10s %-7s %s%s\n", "type", "total", pterm.Green("in     "), pterm.Cyan("out"))
			// Sort type names for consistent output
			typeNames := make([]string, 0, len(byType))
			for t := range byType {
				typeNames = append(typeNames, t)
			}
			slices.Sort(typeNames)
			for _, t := range typeNames {
				ts := byType[t]
				fmt.Fprintf(&b, "  %-10s %-7d %s%s\n", t, ts.Total, inC(ts.Incoming), outC(ts.Outgoing))
			}
			fmt.Fprintf(&b, "  %-10s %-7d %s%s\n", "total", stats.Total, inC(totalIn), outC(totalOut))

			internal.PrintOutput(cmd.Flags(), stats, b.String())
			return
		}

		if tpID != "" {
			tpid := internal.ParseUUID(cmd.Flags(), "transport-id", tpID)
			tp, err := rpcClient.Transport(tpid)
			internal.Catch(cmd.Flags(), err)
			PrintTransports(cmd.Flags(), tp)
			return
		}

		var pks cipher.PubKeys
		if filterPubKeys != nil {
			internal.Catch(cmd.Flags(), pks.Set(strings.Join(filterPubKeys, ",")))
		}
		transports, err := rpcClient.Transports(filterTypes, pks, showLogs)
		internal.Catch(cmd.Flags(), err)

		// --more enrichment: version (from TPD-integrated uptimes) and
		// country/service tags (from service-discovery). Only bother when
		// there are transports to annotate — a filtered query (`-p`/`-i`)
		// that matches nothing must not pay for four network fetches. The
		// four are independent, so run them concurrently instead of
		// serially (they dominate the command's wall time), and pull the
		// uptimes with days=1: only the .version/.on fields are read here,
		// so the 30-day daily bitmap for every visor was pure over-fetch.
		if showMore && len(transports) > 0 {
			var wg sync.WaitGroup
			wg.Add(4)
			go func() {
				defer wg.Done()
				utData = clirpc.FetchIntegratedUptimesDays(cmd.Flags(), utURL, cacheFileUT, cacheFilesAge, 1)
			}()
			go func() {
				defer wg.Done()
				proxyData = clirpc.FetchCachedServiceURL(cmd.Flags(), cacheFileSDProxy, sdURL+"/api/services?type="+servicedisc.ServiceTypeProxy, cacheFilesAge)
			}()
			go func() {
				defer wg.Done()
				vpnData = clirpc.FetchCachedServiceURL(cmd.Flags(), cacheFileSDVPN, sdURL+"/api/services?type="+servicedisc.ServiceTypeVPN, cacheFilesAge)
			}()
			go func() {
				defer wg.Done()
				visorData = clirpc.FetchCachedServiceURL(cmd.Flags(), cacheFileSDVisor, sdURL+"/api/services?type="+servicedisc.ServiceTypeVisor, cacheFilesAge)
			}()
			wg.Wait()
		}

		// Get transport logs for bandwidth display
		var logEntries []visorapi.TransportLogEntry
		bwByTpID := make(map[string]struct{ recv, sent uint64 })
		if bwDays > 0 {
			logEntries, err = rpcClient.GetTransportLogs(bwDays)
			if err != nil {
				cmdutil.Eprintf("Warning: Failed to get transport logs: %v\n", err)
			} else if len(logEntries) == 0 {
				cmdutil.Eprintf("Note: No transport log entries found for the last %d day(s)\n", bwDays)
			}
			// Aggregate bandwidth by tpID (sum across all days)
			for _, entry := range logEntries {
				existing := bwByTpID[entry.TpID.String()]
				existing.recv += entry.RecvBytes
				existing.sent += entry.SentBytes
				bwByTpID[entry.TpID.String()] = existing
			}
		}

		// If showing inactive transports, find those in logs but not in current transports
		var inactiveTransports []inactiveTransport
		if showInactive && bwDays > 0 {
			// Build set of active transport IDs
			activeIDs := make(map[string]bool)
			for _, tp := range transports {
				activeIDs[tp.ID.String()] = true
			}
			inactiveTransports = transportsOnlyInLogs(logEntries, activeIDs, bwByTpID)
		}

		PrintTransportsWithBandwidth(cmd.Flags(), bwByTpID, inactiveTransports, transports...)
	},
}

// transportsOnlyInLogs lists each logged transport that is not listed yet once,
// with its total. The log has one entry per transport and day.
func transportsOnlyInLogs(logEntries []visorapi.TransportLogEntry, listed map[string]bool, totals map[string]struct{ recv, sent uint64 }) []inactiveTransport {
	var inactive []inactiveTransport
	for _, entry := range logEntries {
		id := entry.TpID.String()
		if listed[id] {
			continue
		}
		listed[id] = true
		inactive = append(inactive, inactiveTransport{
			ID:        entry.TpID,
			RecvBytes: totals[id].recv,
			SentBytes: totals[id].sent,
		})
	}
	return inactive
}

// typeStat holds the per-transport-type count breakdown for `tp -s`:
// total, plus incoming (we accepted) vs outgoing (we dialed).
type typeStat struct {
	Total    int `json:"total"`
	Incoming int `json:"incoming"`
	Outgoing int `json:"outgoing"`
}

// statsOutput is the JSON/text payload for `tp -s`.
type statsOutput struct {
	Total        int                  `json:"total"`
	Incoming     int                  `json:"incoming"`
	Outgoing     int                  `json:"outgoing"`
	UniqueVisors int                  `json:"unique_visors"`
	ByType       map[string]*typeStat `json:"by_type"`
}

// netStatsOutput is the JSON/text payload for `tp disc -s` (the network-wide
// summary from Transport Discovery). Direction (in/out) is a per-visor
// concept with no network-wide meaning, so only totals are reported.
type netStatsOutput struct {
	Total        int            `json:"total_transports"`
	ByType       map[string]int `json:"by_type"`
	UniqueVisors int            `json:"unique_visors"`
}

// printNetworkTransportSummary fetches the network-wide transport summary from
// the Transport Discovery at baseURL and writes it via the standard CLI output
// path (honoring --json/--jq). It is the shared implementation behind
// `tp disc -s`.
func printNetworkTransportSummary(cmd *cobra.Command, baseURL string) {
	ns := fetchNetworkTransportStats(cmd, baseURL)

	var b strings.Builder
	fmt.Fprintf(&b, "Network transports:  %d\n", ns.Total)
	fmt.Fprintf(&b, "Unique visors:       %d\n\n", ns.UniqueVisors)
	fmt.Fprintf(&b, "  %-10s %s\n", "type", "total")
	typeNames := make([]string, 0, len(ns.ByType))
	for t := range ns.ByType {
		typeNames = append(typeNames, t)
	}
	slices.Sort(typeNames)
	for _, t := range typeNames {
		fmt.Fprintf(&b, "  %-10s %d\n", t, ns.ByType[t])
	}
	fmt.Fprintf(&b, "  %-10s %d\n", "total", ns.Total)

	internal.PrintOutput(cmd.Flags(), ns, b.String())
}

// fetchNetworkTransportStats returns the network-wide transport summary from
// the Transport Discovery at baseURL. It prefers the server-side aggregate
// endpoint (GET /all-transports/stats), so it fetches a small JSON summary
// rather than the whole transport list. If that endpoint is unavailable
// (older TPD), it falls back to fetching /all-transports and counting
// client-side.
func fetchNetworkTransportStats(cmd *cobra.Command, baseURL string) netStatsOutput {
	base := strings.TrimRight(baseURL, "/")
	if body, err := clirpc.FetchServiceURL(cmd.Flags(), base+"/all-transports/stats"); err == nil {
		var ns netStatsOutput
		if json.Unmarshal(body, &ns) == nil && ns.ByType != nil {
			return ns
		}
	}

	// Fallback for older TPDs: fetch the full list and count client-side.
	body, err := clirpc.FetchServiceURL(cmd.Flags(), base+"/all-transports")
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to fetch network transport summary: %w", err))
	}
	ns, err := countTransportList(body)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to parse transport list: %w", err))
	}
	return ns
}

// countTransportList aggregates an /all-transports JSON array into the same
// summary shape the server-side /all-transports/stats endpoint returns. It is
// the client-side fallback used against TPDs that predate the stats endpoint.
func countTransportList(body []byte) (netStatsOutput, error) {
	var entries []struct {
		Edges []string `json:"edges"`
		Type  string   `json:"type"`
	}
	if err := json.Unmarshal(body, &entries); err != nil {
		return netStatsOutput{}, err
	}
	ns := netStatsOutput{ByType: make(map[string]int)}
	uniqueVisors := make(map[string]struct{})
	for _, e := range entries {
		ns.Total++
		ns.ByType[e.Type]++
		for _, edge := range e.Edges {
			if edge != "" {
				uniqueVisors[edge] = struct{}{}
			}
		}
	}
	ns.UniqueVisors = len(uniqueVisors)
	return ns, nil
}

// inactiveTransport represents a transport that is no longer active but has bandwidth history
type inactiveTransport struct {
	ID        uuid.UUID
	RecvBytes uint64
	SentBytes uint64
}

var (
	utData    string
	vpnData   string
	proxyData string
	visorData string
)

// PrintTransports prints transports used by the visor
func PrintTransports(cmdFlags *pflag.FlagSet, tps ...*visorapi.TransportSummary) {
	sortTransports(tps...)

	var versionsByPK map[string]string
	if showMore && len(utData) > 0 {
		type uptimeEntry struct {
			PK      string `json:"pk"`
			Version string `json:"version"`
		}
		var utEntries []uptimeEntry
		err := json.Unmarshal([]byte(utData), &utEntries)
		internal.Catch(cmdFlags, err)

		versionsByPK = make(map[string]string, len(utEntries))
		for _, e := range utEntries {
			versionsByPK[e.PK] = e.Version
		}
	}

	type geoInfo struct {
		Country string `json:"country"`
	}

	type serviceEntry struct {
		Address string  `json:"address"`
		Geo     geoInfo `json:"geo"`
	}

	proxyByPK := make(map[string]string)
	vpnByPK := make(map[string]string)
	visorByPK := make(map[string]string)

	if showMore && len(proxyData) > 0 {
		var proxyEntries []serviceEntry
		err := json.Unmarshal([]byte(proxyData), &proxyEntries)
		internal.Catch(cmdFlags, err)
		for _, e := range proxyEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			proxyByPK[pk] = e.Geo.Country
		}
	}

	if showMore && len(vpnData) > 0 {
		var vpnEntries []serviceEntry
		err := json.Unmarshal([]byte(vpnData), &vpnEntries)
		internal.Catch(cmdFlags, err)
		for _, e := range vpnEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			vpnByPK[pk] = e.Geo.Country
		}
	}

	if showMore && len(visorData) > 0 {
		var visorEntries []serviceEntry
		err := json.Unmarshal([]byte(visorData), &visorEntries)
		internal.Catch(cmdFlags, err)
		for _, e := range visorEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			visorByPK[pk] = e.Geo.Country
		}
	}

	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 5, ' ', tabwriter.TabIndent)

	if showMore && bwDays > 0 {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tversion\tcountry\tservices\tlatency\trecv\tsent"+linkHeader())
		internal.Catch(cmdFlags, err)
	} else if showMore {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tversion\tcountry\tservices\tlatency"+linkHeader())
		internal.Catch(cmdFlags, err)
	} else if bwDays > 0 {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tlatency\trecv\tsent"+linkHeader())
		internal.Catch(cmdFlags, err)
	} else {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel"+linkHeader())
		internal.Catch(cmdFlags, err)
	}

	type outputTP = clitp.Transport

	var outputTPS []outputTP
	for _, tp := range tps {
		if tp == nil {
			continue
		}
		// The mode column doubles as the direction indicator: "out" when
		// this visor dialed the transport, "in" when it accepted an
		// inbound dial. Setup transports override to "setup".
		tpMode := "out"
		if !tp.Initiator {
			tpMode = "in"
		}
		if tp.Setup {
			tpMode = "setup"
		}

		// Extract bandwidth before clearing log
		var recvBytes, sentBytes uint64
		if tp.Log != nil {
			if tp.Log.RecvBytes != nil {
				recvBytes = *tp.Log.RecvBytes
			}
			if tp.Log.SentBytes != nil {
				sentBytes = *tp.Log.SentBytes
			}
		}
		tp.Log = nil

		version := ""
		if showMore && versionsByPK != nil {
			version = versionsByPK[tp.Remote.String()]
		}

		var country, services string
		pk := tp.Remote.String()
		proxyCountry, inProxy := proxyByPK[pk]
		vpnCountry, inVPN := vpnByPK[pk]
		visorCountry, inVisor := visorByPK[pk]

		// Build services list
		var svcList []string
		var countries []string

		if inProxy {
			svcList = append(svcList, "proxy")
			countries = append(countries, proxyCountry)
		}
		if inVPN {
			svcList = append(svcList, "vpn")
			countries = append(countries, vpnCountry)
		}
		if inVisor {
			svcList = append(svcList, "visor")
			countries = append(countries, visorCountry)
		}

		if len(svcList) > 0 {
			services = strings.Join(svcList, ",")
			// Deduplicate countries
			countryMap := make(map[string]bool)
			var uniqueCountries []string
			for _, c := range countries {
				if c != "" && !countryMap[c] {
					countryMap[c] = true
					uniqueCountries = append(uniqueCountries, c)
				}
			}
			country = strings.Join(uniqueCountries, "/")
		}

		oTP := outputTP{
			Type:          tp.Type,
			ID:            tp.ID,
			Remote:        tp.Remote,
			TpMode:        tpMode,
			Label:         tp.Label,
			Version:       version,
			Country:       country,
			Services:      services,
			LatencyMS:     tp.LatencyMS,
			RecvBytes:     recvBytes,
			SentBytes:     sentBytes,
			RemoteIP:      tp.RemoteIP,
			RemoteCountry: tp.RemoteCountry,
			Endpoint:      tp.Endpoint,
		}
		outputTPS = append(outputTPS, oTP)

		latency := formatLatencyMS(tp.LatencyMS)
		if showMore && bwDays > 0 {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, version, country, services,
				latency, formatBytes(recvBytes), formatBytes(sentBytes), linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		} else if showMore {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, version, country, services, latency, linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		} else if bwDays > 0 {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, latency,
				formatBytes(recvBytes), formatBytes(sentBytes), linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		} else {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		}
	}

	internal.Catch(cmdFlags, w.Flush())
	internal.PrintOutput(cmdFlags, outputTPS, b.String())
}

// formatLatencyMS renders a transport-level latency value in ms;
// "-" when unmeasured. Sister to formatLatency in tp-metrics.go,
// which works on the store.TransportLatency aggregate type.
func formatLatencyMS(ms float64) string {
	if ms <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.0fms", ms)
}

func sortTransports(tps ...*visorapi.TransportSummary) {
	slices.SortFunc(tps, func(a, b *visorapi.TransportSummary) int {
		return cmp.Compare(a.ID.String(), b.ID.String())
	})
}

// formatBytes formats bytes in human-readable format (KB, MB, GB)
func formatBytes(bytes uint64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.2fGB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.2fMB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.2fKB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%dB", bytes)
	}
}

// PrintTransportsWithBandwidth prints transports with bandwidth data from logs
func PrintTransportsWithBandwidth(cmdFlags *pflag.FlagSet, bwByTpID map[string]struct{ recv, sent uint64 }, inactive []inactiveTransport, tps ...*visorapi.TransportSummary) {
	sortTransports(tps...)

	var versionsByPK map[string]string
	if showMore && len(utData) > 0 {
		type uptimeEntry struct {
			PK      string `json:"pk"`
			Version string `json:"version"`
		}
		var utEntries []uptimeEntry
		err := json.Unmarshal([]byte(utData), &utEntries)
		internal.Catch(cmdFlags, err)

		versionsByPK = make(map[string]string, len(utEntries))
		for _, e := range utEntries {
			versionsByPK[e.PK] = e.Version
		}
	}

	type geoInfo struct {
		Country string `json:"country"`
	}

	type serviceEntry struct {
		Address string  `json:"address"`
		Geo     geoInfo `json:"geo"`
	}

	proxyByPK := make(map[string]string)
	vpnByPK := make(map[string]string)
	visorByPK := make(map[string]string)

	if showMore && len(proxyData) > 0 {
		var proxyEntries []serviceEntry
		err := json.Unmarshal([]byte(proxyData), &proxyEntries)
		internal.Catch(cmdFlags, err)
		for _, e := range proxyEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			proxyByPK[pk] = e.Geo.Country
		}
	}

	if showMore && len(vpnData) > 0 {
		var vpnEntries []serviceEntry
		err := json.Unmarshal([]byte(vpnData), &vpnEntries)
		internal.Catch(cmdFlags, err)
		for _, e := range vpnEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			vpnByPK[pk] = e.Geo.Country
		}
	}

	if showMore && len(visorData) > 0 {
		var visorEntries []serviceEntry
		err := json.Unmarshal([]byte(visorData), &visorEntries)
		internal.Catch(cmdFlags, err)
		for _, e := range visorEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			visorByPK[pk] = e.Geo.Country
		}
	}

	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 5, ' ', tabwriter.TabIndent)

	// Print header
	if showMore && bwDays > 0 {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tversion\tcountry\tservices\tlatency\trecv\tsent"+linkHeader())
		internal.Catch(cmdFlags, err)
	} else if showMore {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tversion\tcountry\tservices\tlatency"+linkHeader())
		internal.Catch(cmdFlags, err)
	} else if bwDays > 0 {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tlatency\trecv\tsent"+linkHeader())
		internal.Catch(cmdFlags, err)
	} else {
		_, err := fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel"+linkHeader())
		internal.Catch(cmdFlags, err)
	}

	type outputTP = clitp.Transport

	var outputTPS []outputTP

	// Track line numbers that are inactive (for red coloring)
	inactiveLines := make(map[int]bool)
	lineNum := 1 // Start at 1 (line 0 is header)

	// Add active transports
	for _, tp := range tps {
		if tp == nil {
			continue
		}
		// The mode column doubles as the direction indicator: "out" when
		// this visor dialed the transport, "in" when it accepted an
		// inbound dial. Setup transports override to "setup".
		tpMode := "out"
		if !tp.Initiator {
			tpMode = "in"
		}
		if tp.Setup {
			tpMode = "setup"
		}

		// Use bandwidth from aggregated logs if available, otherwise from current transport
		var recvBytes, sentBytes uint64
		if bw, ok := bwByTpID[tp.ID.String()]; ok && bwDays > 0 {
			recvBytes = bw.recv
			sentBytes = bw.sent
		} else if tp.Log != nil {
			if tp.Log.RecvBytes != nil {
				recvBytes = *tp.Log.RecvBytes
			}
			if tp.Log.SentBytes != nil {
				sentBytes = *tp.Log.SentBytes
			}
		}
		tp.Log = nil

		version := ""
		if showMore && versionsByPK != nil {
			version = versionsByPK[tp.Remote.String()]
		}

		var country, services string
		pk := tp.Remote.String()
		proxyCountry, inProxy := proxyByPK[pk]
		vpnCountry, inVPN := vpnByPK[pk]
		visorCountry, inVisor := visorByPK[pk]

		// Build services list
		var svcList []string
		var countries []string

		if inProxy {
			svcList = append(svcList, "proxy")
			countries = append(countries, proxyCountry)
		}
		if inVPN {
			svcList = append(svcList, "vpn")
			countries = append(countries, vpnCountry)
		}
		if inVisor {
			svcList = append(svcList, "visor")
			countries = append(countries, visorCountry)
		}

		if len(svcList) > 0 {
			services = strings.Join(svcList, ",")
			// Deduplicate countries
			countryMap := make(map[string]bool)
			var uniqueCountries []string
			for _, c := range countries {
				if c != "" && !countryMap[c] {
					countryMap[c] = true
					uniqueCountries = append(uniqueCountries, c)
				}
			}
			country = strings.Join(uniqueCountries, "/")
		}

		oTP := outputTP{
			Type:          tp.Type,
			ID:            tp.ID,
			Remote:        tp.Remote,
			TpMode:        tpMode,
			Label:         tp.Label,
			Version:       version,
			Country:       country,
			Services:      services,
			LatencyMS:     tp.LatencyMS,
			RecvBytes:     recvBytes,
			SentBytes:     sentBytes,
			RemoteIP:      tp.RemoteIP,
			RemoteCountry: tp.RemoteCountry,
			Endpoint:      tp.Endpoint,
		}
		outputTPS = append(outputTPS, oTP)

		latency := formatLatencyMS(tp.LatencyMS)
		if showMore && bwDays > 0 {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, version, country, services,
				latency, formatBytes(recvBytes), formatBytes(sentBytes), linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		} else if showMore {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, version, country, services, latency, linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		} else if bwDays > 0 {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, latency,
				formatBytes(recvBytes), formatBytes(sentBytes), linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		} else {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s%s\n",
				tp.Type, tp.ID, tp.Remote, tpMode, tp.Label, linkCells(tp.Endpoint))
			internal.Catch(cmdFlags, err)
		}
		lineNum++
	}

	// Add inactive transports to the same table (if any)
	for _, itp := range inactive {
		oTP := outputTP{
			ID:        itp.ID,
			TpMode:    "inactive",
			RecvBytes: itp.RecvBytes,
			SentBytes: itp.SentBytes,
			Inactive:  true,
		}
		outputTPS = append(outputTPS, oTP)

		if showMore && bwDays > 0 {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				"-", itp.ID, "-", "inactive", "-", "-", "-", "-", "-",
				formatBytes(itp.RecvBytes), formatBytes(itp.SentBytes), linkCells(nil))
			internal.Catch(cmdFlags, err)
		} else if showMore {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				"-", itp.ID, "-", "inactive", "-", "-", "-", "-", "-", linkCells(nil))
			internal.Catch(cmdFlags, err)
		} else if bwDays > 0 {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n",
				"-", itp.ID, "-", "inactive", "-", "-",
				formatBytes(itp.RecvBytes), formatBytes(itp.SentBytes), linkCells(nil))
			internal.Catch(cmdFlags, err)
		} else {
			_, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s%s\n",
				"-", itp.ID, "-", "inactive", "-", linkCells(nil))
			internal.Catch(cmdFlags, err)
		}
		inactiveLines[lineNum] = true
		lineNum++
	}

	// Flush and format table with red coloring for inactive lines
	internal.Catch(cmdFlags, w.Flush())

	var tableOutput strings.Builder
	lines := strings.Split(b.String(), "\n")
	for i, line := range lines {
		if line == "" {
			continue
		}
		if inactiveLines[i] {
			tableOutput.WriteString(pterm.Red(line))
		} else {
			tableOutput.WriteString(line)
		}
		tableOutput.WriteString("\n")
	}

	internal.PrintOutput(cmdFlags, outputTPS, tableOutput.String())
}

// renderTransportListLive builds a slim transport-listing snapshot for
// the --live view. It honors --types/--pks/--logs and
// --bw so the live view matches whatever filter the user typed, but
// deliberately skips --more (per-tick UT/SD/visor SD fetches would
// blow the refresh budget) and inactive transports (their state
// doesn't change live). Bandwidth is read from each tick's
// Transports() RPC — tp.Log already aggregates send/recv counters —
// so the numbers tick up in place.
func renderTransportListLive(rpcClient visorapi.API) (string, error) {
	var pks cipher.PubKeys
	if filterPubKeys != nil {
		if err := pks.Set(strings.Join(filterPubKeys, ",")); err != nil {
			return "", err
		}
	}
	transports, err := rpcClient.Transports(filterTypes, pks, showLogs)
	if err != nil {
		return "", err
	}

	bwByTpID := make(map[string]struct{ recv, sent uint64 })
	if bwDays > 0 {
		logEntries, lerr := rpcClient.GetTransportLogs(bwDays)
		if lerr == nil {
			for _, entry := range logEntries {
				existing := bwByTpID[entry.TpID.String()]
				existing.recv += entry.RecvBytes
				existing.sent += entry.SentBytes
				bwByTpID[entry.TpID.String()] = existing
			}
		}
	}

	sortTransports(transports...)

	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', tabwriter.TabIndent)
	if bwDays > 0 {
		fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tlatency\trecv\tsent"+linkHeader()) //nolint:errcheck
	} else {
		fmt.Fprintln(w, "type\tid\tremote_pk\tmode\tlabel\tlatency\trecv\tsent"+linkHeader()) //nolint:errcheck
	}

	for _, tp := range transports {
		if tp == nil {
			continue
		}
		// The mode column doubles as the direction indicator: "out" when
		// this visor dialed the transport, "in" when it accepted an
		// inbound dial. Setup transports override to "setup".
		tpMode := "out"
		if !tp.Initiator {
			tpMode = "in"
		}
		if tp.Setup {
			tpMode = "setup"
		}

		var recvBytes, sentBytes uint64
		if bw, ok := bwByTpID[tp.ID.String()]; ok && bwDays > 0 {
			recvBytes = bw.recv
			sentBytes = bw.sent
		} else if tp.Log != nil {
			if tp.Log.RecvBytes != nil {
				recvBytes = *tp.Log.RecvBytes
			}
			if tp.Log.SentBytes != nil {
				sentBytes = *tp.Log.SentBytes
			}
		}

		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s%s\n", //nolint:errcheck
			tp.Type, tp.ID, tp.Remote, tpMode, tp.Label,
			formatLatencyMS(tp.LatencyMS),
			formatBytes(recvBytes), formatBytes(sentBytes), linkCells(tp.Endpoint))
	}
	if err := w.Flush(); err != nil {
		return "", err
	}

	out := b.String()
	out += fmt.Sprintf("\n%d transport(s)\n", len(transports))
	return out, nil
}
