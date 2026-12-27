// Package clitp cmd/skywire-cli/commands/tp/tp-add-pv.go c4-vis-cli
package clitp

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/servicedisc"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// isVisorUnreachableError checks if the error indicates the remote visor is unreachable
// Only return true for clear "remote visor unreachable" errors, not local connection issues
func isVisorUnreachableError(err error, remotePK string) bool {
	if err == nil {
		return false
	}
	errStr := err.Error()
	// Only consider it unreachable if the error specifically mentions the remote PK
	// and indicates a dial timeout or EOF
	if strings.Contains(errStr, remotePK) {
		if strings.Contains(errStr, "timeout") || strings.Contains(errStr, "EOF") {
			return true
		}
	}
	// Also check for explicit dmsg dial failures to the remote
	if strings.Contains(errStr, "dmsg dial") && strings.Contains(errStr, "timeout") {
		return true
	}
	return false
}

var (
	pvCount          int
	pvTransportType  string
	pvTimeout        time.Duration
	pvSDURL          string
	pvUTURL          string
	pvTPDURL         string
	pvDmsgURL        string
	pvCacheFileSD    string
	pvCacheFileUT    string
	pvCacheFileTPD   string
	pvCacheFileDmsgD string
	pvCacheFilesAge  int
	pvNoFilterOnline bool
	pvForceAttempt   bool
	pvRetries        int
	pvMinTransports  int
	pvRemoteVisors   []string
)

func init() {
	addPvCmd.Flags().IntVarP(&pvCount, "count", "n", 5, "number of public visors to add transports to")
	addPvCmd.Flags().StringVarP(&pvTransportType, "type", "t", "", "transport type ("+knownTypes()+"; default stcpr, swtr in a browser)")
	addPvCmd.Flags().DurationVarP(&pvTimeout, "timeout", "o", 0, "operation timeout")
	addPvCmd.Flags().StringVarP(&pvSDURL, "sdurl", "a", deployment.Prod.ServiceDiscovery, "service discovery url")
	addPvCmd.Flags().StringVarP(&pvUTURL, "uturl", "w", deployment.Prod.TransportDiscovery, "uptime tracker url (TPD integrated)")
	addPvCmd.Flags().StringVarP(&pvTPDURL, "tpdurl", "d", deployment.Prod.TransportDiscovery, "transport discovery url")
	addPvCmd.Flags().StringVar(&pvDmsgURL, "dmsg", deployment.Prod.DmsgDiscovery, "dmsg discovery url")
	addPvCmd.Flags().StringVar(&pvCacheFileSD, "cfs", os.TempDir()+"/visorsd.json", "SD cache file location")
	addPvCmd.Flags().StringVar(&pvCacheFileUT, "cfu", os.TempDir()+"/ut.json", "UT cache file location")
	addPvCmd.Flags().StringVar(&pvCacheFileTPD, "cft", os.TempDir()+"/tpd.json", "TPD cache file location")
	addPvCmd.Flags().StringVar(&pvCacheFileDmsgD, "cfdd", os.TempDir()+"/dmsgd.json", "Dmsg Discovery cache file location")
	addPvCmd.Flags().IntVarP(&pvCacheFilesAge, "cfa", "m", 5, "update cache files if older than n minutes")
	addPvCmd.Flags().BoolVarP(&pvNoFilterOnline, "noton", "f", false, "do not filter by online status")
	addPvCmd.Flags().BoolVar(&pvForceAttempt, "force", false, "attempt dmsg transport without checking dmsg discovery")
	addPvCmd.Flags().IntVar(&pvRetries, "retries", 1, "number of times to retry per transport type")
	addPvCmd.Flags().IntVar(&pvMinTransports, "min", 0, "minimum transport count for target visors")
	addPvCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	addPvCmd.Flags().StringSliceVar(&pvRemoteVisors, "remote", nil, "request public visor transports on remote visor(s) via TPS (comma-separated PKs)")
	clirpc.RegisterFetchFlags(addPvCmd)
	addTpCmd.AddCommand(addPvCmd)
}

var addPvCmd = &cobra.Command{
	Use:   "pv",
	Short: "Add transports to public visors",
	Long: `Add transports to public visors, starting with those that have the most transports.

  Fetches public visors from service discovery and attempts to establish
  transports to the top N visors (by transport count). This is useful for
  improving network connectivity and reachability.`,
	Run: func(cmd *cobra.Command, _ []string) {
		if pvRetries < 1 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--retries must be at least 1, not %d", pvRetries))
		}
		if pvTransportType != "" && !types.Valid(types.Type(pvTransportType)) {
			logger.Fatal("Invalid transport type (use one of "+knownTypes()+"): ", pvTransportType)
		}

		jsonOut, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		// Get local visor's PK to exclude from targets
		overview, err := rpcClient.Overview()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to get visor overview: %w", err))
		}
		localPK := overview.PubKey.String()

		// Fetch public visors from service discovery
		sds, err := clirpc.FetchCachedService(cmd.Flags(), pvCacheFileSD, pvSDURL+"/api/services?type="+servicedisc.ServiceTypeVisor, pvCacheFilesAge)
		internal.Catch(cmd.Flags(), err)

		var pks []string
		if pvNoFilterOnline {
			sdJQ := `.[] | .address | split(":")[0]`
			pks, _ = script.Echo(sds).JQ(sdJQ).Replace(`"`, "").Slice() //nolint:errcheck
		} else {
			// Filter by online status
			uts := clirpc.FetchIntegratedUptimes(cmd.Flags(), pvUTURL, pvCacheFileUT, pvCacheFilesAge)
			if uts == "" {
				uts = "[]"
			}
			joinedJSON := fmt.Sprintf(`{"sd": %s, "ut": %s}`, sds, uts)
			jqFilter := `
			[ .ut[] | select(.on) | .pk ] as $online
			| .sd[]
			| select((.address | split(":")[0]) as $pk | $pk | IN($online[]))
			| .address | split(":")[0]
			`
			pks, _ = script.Echo(joinedJSON).JQ(jqFilter).Replace(`"`, "").Slice() //nolint:errcheck
		}

		if len(pks) == 0 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("no public visors found"))
		}

		// Fetch per-key transport counts from TPD (lightweight, no full entries)
		tpd, err := clirpc.FetchCachedService(cmd.Flags(), pvCacheFileTPD, pvTPDURL+"/all-transports/per-key-stats", pvCacheFilesAge)
		internal.Catch(cmd.Flags(), err)
		var perKeyStats map[string]map[string]int
		if err := json.Unmarshal([]byte(tpd), &perKeyStats); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to parse TPD per-key-stats: %w", err))
		}

		// Extract total transport count per PK
		tpCount := make(map[string]int)
		for pk, stats := range perKeyStats {
			tpCount[pk] = stats["total"]
		}

		// Build sorted list of public visors by transport count
		type visorInfo struct {
			pk    string
			count int
		}
		var candidates []visorInfo
		for _, pk := range pks {
			if pk == localPK {
				continue // Skip self
			}
			count := tpCount[pk]
			if count >= pvMinTransports {
				candidates = append(candidates, visorInfo{pk: pk, count: count})
			}
		}

		// Sort by transport count descending
		slices.SortFunc(candidates, func(a, b visorInfo) int {
			return cmp.Compare(b.count, a.count)
		})

		if len(candidates) == 0 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("no eligible public visors found"))
		}

		// Limit to requested count
		if pvCount > 0 && pvCount < len(candidates) {
			candidates = candidates[:pvCount]
		}

		// Handle --remote flag: request transports on remote visors via TPS (in parallel)
		if len(pvRemoteVisors) > 0 {
			// Parse remote visor PKs
			var remotePKs []cipher.PubKey
			for _, pkStr := range pvRemoteVisors {
				var pk cipher.PubKey
				if err := pk.Set(pkStr); err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid remote visor PK %s: %w", pkStr, err))
				}
				remotePKs = append(remotePKs, pk)
			}

			// Default to stcpr; a visor in a browser tab can only open WebTransport.
			tpType := pvTransportType
			if tpType == "" {
				tpType = "stcpr"
				if runtime.GOOS == "js" {
					tpType = "swtr"
				}
			}

			// Check if embedded TPS is running
			tpsStatus, tpsStatusErr := rpcClient.TPSStatus()
			useEmbeddedTPS := tpsStatusErr == nil && tpsStatus != nil && tpsStatus.Enabled

			// Process remote visors sequentially with streaming output
			var tpsResults []*visorapi.TPSTransportResponse
			totalSuccess := 0
			totalFail := 0

			if !jsonOut {
				cmdutil.Printf("Requesting transports to %d public visors on %d remote visor(s) via TPS...\n\n", len(candidates), len(remotePKs))
			}

			for i, remotePK := range remotePKs {
				successCount := 0
				failCount := 0
				skipped := false

				// Request transports to each public visor candidate
				for _, candidate := range candidates {
					var targetPK cipher.PubKey
					if err := targetPK.Set(candidate.pk); err != nil {
						failCount++
						continue
					}

					var tpResp *visorapi.TPSTransportResponse
					var tpErr error

					if useEmbeddedTPS {
						tpResp, tpErr = rpcClient.TPSAddTransport(remotePK, targetPK, tpType)
					} else {
						// Use external TPS nodes
						tpsNodes, err := rpcClient.GetTransportSetupNodesSorted()
						if err != nil || len(tpsNodes) == 0 {
							failCount++
							continue
						}

						// Try each TPS node
						tpErr = errNoSetupNode
						for _, tpsPK := range tpsNodes {
							if err := rpcClient.TPSExternalHealthCheck(tpsPK); err != nil {
								continue
							}

							tpResp, tpErr = rpcClient.TPSExternalAddTransport(tpsPK, remotePK, targetPK, tpType)
							if tpErr == nil {
								break
							}
						}
					}

					if tpErr != nil {
						failCount++
						// If remote visor is unreachable, skip remaining candidates
						if isVisorUnreachableError(tpErr, remotePK.String()) {
							skipped = true
							failCount += len(candidates) - failCount - successCount
							break
						}
						continue
					}

					if tpResp != nil {
						tpsResults = append(tpsResults, tpResp)
						successCount++
					}
				}

				totalSuccess += successCount
				totalFail += failCount

				// Stream output immediately
				if !jsonOut {
					if skipped {
						cmdutil.Printf("[%d/%d] %s: unreachable (skipped)\n", i+1, len(remotePKs), remotePK.String())
					} else {
						cmdutil.Printf("[%d/%d] %s: %d/%d transports\n", i+1, len(remotePKs), remotePK.String(), successCount, len(candidates))
					}
				}
			}

			// Print final results
			if !jsonOut {
				cmdutil.Printf("\nTotal Summary: %d/%d transports established via TPS\n", totalSuccess, totalSuccess+totalFail)
			}

			if jsonOut {
				internal.PrintOutput(cmd.Flags(), tpsResults, "")
			} else if len(tpsResults) > 0 {
				cmdutil.Printf("\nEstablished %d transports total\n", len(tpsResults))
			}

			if totalFail > 0 && totalSuccess == 0 {
				cmdutil.Exit(1)
			}
			return
		}

		// Fetch dmsg discovery data if needed
		var dmsgkeys []string
		if !pvForceAttempt && (pvTransportType == "" || pvTransportType == "dmsg") {
			dmsgEntries := clirpc.FetchCachedServiceURL(cmd.Flags(), pvCacheFileDmsgD, pvDmsgURL+"/dmsg-discovery/entries", pvCacheFilesAge)
			dmsgkeys, _ = script.Echo(dmsgEntries).JQ(".[]").Replace(`"`, "").Slice() //nolint:errcheck
		}

		contains := func(slice []string, s string) bool {
			return slices.Contains(slice, s)
		}

		// Add transports to candidates
		var results []*visorapi.TransportSummary
		successCount := 0
		failCount := 0

		if !jsonOut {
			cmdutil.Printf("Adding transports to %d public visors (sorted by transport count)...\n\n", len(candidates))
		}

		for i, candidate := range candidates {
			pk := candidate.pk
			var cipherPK cipher.PubKey
			if err := cipherPK.Set(pk); err != nil {
				if !jsonOut {
					logger.Warnf("[%d/%d] Invalid PK %s: %v", i+1, len(candidates), pk, err)
				}
				failCount++
				continue
			}

			if !jsonOut {
				cmdutil.Printf("[%d/%d] %s (%d transports)...\n", i+1, len(candidates), pk, candidate.count)
			}

			// Check dmsg availability if dmsg is explicitly requested
			if !pvForceAttempt && pvTransportType == "dmsg" && !contains(dmsgkeys, pk) {
				if !jsonOut {
					logger.Warnf("  Skipping: not found in dmsg discovery")
				}
				failCount++
				continue
			}

			var tp *visorapi.TransportSummary
			var tpErr error

			if pvTransportType != "" {
				// Specific transport type requested
				for attempt := 1; attempt <= pvRetries; attempt++ {
					tp, tpErr = rpcClient.AddTransport(cipherPK, pvTransportType, pvTimeout, "", false, false)
					if tpErr == nil {
						if !jsonOut {
							logger.Infof("  Established %v transport", pvTransportType)
						}
						break
					}
					if !jsonOut && attempt < pvRetries {
						logger.WithError(tpErr).Warnf("  Failed %v to %s (attempt %d/%d), retrying...", pvTransportType, pk, attempt, pvRetries)
					}
				}
				if tpErr != nil {
					if !jsonOut {
						logger.WithError(tpErr).Warnf("  Failed %v to %s after %d attempts", pvTransportType, pk, pvRetries)
					}
					failCount++
					continue
				}
			} else {
				// No transport type specified - try p2p types only (stcpr, sudph).
				// DMSG transports are relay-based and should not be used for
				// public visor autoconnect — they transit the DMSG server which
				// adds latency and load. Use `tp add <pk> -t dmsg` explicitly
				// if a DMSG transport is specifically needed.
				transportTypes := []types.Type{
					types.STCPR,
					types.SUDPH,
				}

			typeLoop:
				for _, tpType := range transportTypes {
					for attempt := 1; attempt <= pvRetries; attempt++ {
						tp, tpErr = rpcClient.AddTransport(cipherPK, string(tpType), pvTimeout, "", false, false)
						if tpErr == nil {
							if !jsonOut {
								logger.Infof("  Established %v transport", tpType)
							}
							break typeLoop
						}
						if !jsonOut {
							if attempt < pvRetries {
								logger.WithError(tpErr).Warnf("  Failed %v to %s (attempt %d/%d), retrying...", tpType, pk, attempt, pvRetries)
							} else {
								logger.WithError(tpErr).Warnf("  Failed %v to %s after %d attempts", tpType, pk, pvRetries)
							}
						}
					}
				}

				if tpErr != nil {
					failCount++
					continue
				}
			}

			if tp != nil {
				results = append(results, tp)
				successCount++
			}
		}

		// Print results
		if !jsonOut {
			cmdutil.Printf("\nSummary: %d/%d transports established\n", successCount, len(candidates))
		}

		if jsonOut {
			internal.PrintOutput(cmd.Flags(), results, "")
		} else if len(results) > 0 {
			cmdutil.Println("\nEstablished transports:")
			for _, tp := range results {
				PrintTransports(cmd.Flags(), tp)
			}
		}

		if failCount > 0 && successCount == 0 {
			cmdutil.Exit(1)
		}
	},
}

// knownTypes lists every transport type, for help and error text.
func knownTypes() string {
	known := types.Known()
	names := make([]string, len(known))
	for i, t := range known {
		names[i] = string(t)
	}
	return strings.Join(names, ", ")
}
