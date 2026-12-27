// Package pv cmd/skywire-cli/commands/pv/pv.go c4-vis-cli
package pv

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/spf13/cobra"
	"github.com/tidwall/pretty"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/servicedisc"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

var (
	serviceType    = servicedisc.ServiceTypeVisor
	sdURL          string
	tpdURL         string
	cacheDirSD     string
	cacheDirTPD    string
	cacheFilesAge  int
	rawData        bool
	noFilterOnline bool
	country        string
	version        string
	stats          bool
	showTransports bool
	showVersion    bool
	showByType     bool
	minTransports  int
)

// cacheDirPath returns a cache directory path based on the service URL host
func cacheDirPath(serviceURL string) string {
	u, err := url.Parse(serviceURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return filepath.Join(os.TempDir(), u.Host)
}

// cacheFile returns the full cache file path for a given URL.
// If cacheDir is empty, returns "" (disables caching).
// Creates the cache directory if it doesn't exist.
// Generates simple, descriptive filenames (e.g., "visor.json", "uptimes.json").
func cacheFile(cacheDir, fullURL string) string {
	if cacheDir == "" {
		return ""
	}

	u, err := url.Parse(fullURL)
	if err != nil {
		return ""
	}

	// Create cache directory if it doesn't exist
	if err := os.MkdirAll(cacheDir, 0750); err != nil {
		return ""
	}

	// Extract a simple, meaningful name from the URL
	var name string

	// Check for service type in query (e.g., ?type=visor -> visor.json)
	if typeVal := u.Query().Get("type"); typeVal != "" {
		name = typeVal
	} else {
		// Use the last path segment (e.g., /uptimes -> uptimes.json)
		path := strings.TrimSuffix(u.Path, "/")
		if idx := strings.LastIndex(path, "/"); idx >= 0 {
			name = path[idx+1:]
		} else {
			name = strings.TrimPrefix(path, "/")
		}
	}

	if name == "" {
		name = "cache"
	}

	return filepath.Join(cacheDir, name+".json")
}

// getDeployment returns the production deployment config
func getDeployment() deployment.Services {
	return deployment.Prod
}

func init() {
	dep := getDeployment()

	RootCmd.Flags().StringVarP(&sdURL, "sdurl", "a", dep.ServiceDiscovery, "service discovery url")
	RootCmd.Flags().StringVarP(&tpdURL, "tpdurl", "d", dep.TransportDiscovery, "transport discovery url (also serves the integrated uptime tracker)")
	RootCmd.Flags().BoolVarP(&rawData, "raw", "r", false, "print raw json data")
	RootCmd.Flags().BoolVarP(&noFilterOnline, "noton", "o", false, "do not filter by online status")
	RootCmd.Flags().StringVar(&cacheDirSD, "cds", cacheDirPath(dep.ServiceDiscovery), "SD cache dir (\"\" to disable)")
	RootCmd.Flags().StringVar(&cacheDirTPD, "cdt", cacheDirPath(dep.TransportDiscovery), "TPD cache dir, shared by transports + uptime (\"\" to disable)")
	RootCmd.Flags().IntVarP(&cacheFilesAge, "cfa", "m", 5, "refetch cached data older than n minutes (0 = always fetch fresh, e.g. for 'watch')")
	RootCmd.Flags().StringVarP(&country, "country", "c", "", "filter by country code")
	RootCmd.Flags().StringVarP(&version, "version", "v", "", "filter by version")
	RootCmd.Flags().BoolVarP(&stats, "stats", "s", false, "return only a count of the results")
	RootCmd.Flags().BoolVarP(&showTransports, "transports", "t", false, "show transport count per visor")
	RootCmd.Flags().BoolVarP(&showVersion, "showversion", "V", false, "show version per visor (implies -t; from the TPD-integrated uptime data pv already fetches)")
	RootCmd.Flags().BoolVarP(&showByType, "bytype", "y", false, "break the transport count down by type (implies -t): total + per-type columns")
	RootCmd.Flags().IntVarP(&minTransports, "min", "n", 0, "minimum transport count (requires -t)")
	RootCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	clirpc.RegisterFetchFlags(RootCmd)
}

// RootCmd is the command for listing public visors
var RootCmd = &cobra.Command{
	Use:   "pv",
	Short: "Public Visors",
	Long: fmt.Sprintf(`List public visors from service discovery
%v/api/services?type=%v

Returns only public keys, one per line.
Use -t to show transport counts per visor.

Cache files are stored in directories named after service hosts.
Set cache dir to "" to disable caching for that service.`, getDeployment().ServiceDiscovery, serviceType),
	Run: func(cmd *cobra.Command, _ []string) {
		// --bytype is a richer form of --transports; it needs the same TPD fetch.
		if showByType {
			showTransports = true
		}
		// --showversion needs the per-PK result rows that the transport path
		// builds; the version itself costs no extra request (see verByPK).
		if showVersion {
			showTransports = true
		}
		// Build full URLs with endpoints. Uptime and transports both come
		// from the transport-discovery base: the uptime tracker is
		// TPD-integrated (CXO-backed v3), so there is no separate uptime
		// endpoint or cache — never the deprecated standalone tracker.
		// pk -> version, filled from the uptime rows pv already fetches.
		verByPK := map[string]string{}
		sdFullURL := sdURL + "/api/services?type=" + serviceType
		// pv only filters by the online flag, so request the 1-day uptime
		// window (still carries .on) instead of the 30-day daily bitmap.
		utFullURL := clirpc.IntegratedUptimeURLDays(tpdURL, 1)
		tpdFullURL := clirpc.TransportCountsURL(tpdURL)

		// Fetch SD
		sds, err := clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDirSD, sdFullURL), sdFullURL, cacheFilesAge)
		internal.Catch(cmd.Flags(), err)
		if rawData {
			internal.PrintRawJSON(cmd.Flags(), sds, string(pretty.Color(pretty.Pretty([]byte(sds)), nil)))
			return
		}

		// The uptime rows give the online filter and the versions.
		var uts string
		if !noFilterOnline || showVersion {
			uts, err = clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDirTPD, utFullURL), utFullURL, cacheFilesAge)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("uptime tracker: %w (--noton lists without the online status)", err))
			}
		}
		if showVersion {
			verByPK, err = versionsByPK(uts)
			internal.Catch(cmd.Flags(), err)
		}

		// Get list of PKs first (we'll need this for transport counting)
		var pks []string

		// No filtering by online status - just get PKs from SD
		if noFilterOnline {
			sdJQ := `.[]`
			if country != "" {
				sdJQ += ` | select(.geo.country == "` + country + `")`
			}
			if version != "" {
				sdJQ += ` | select(.version | startswith("` + version + `"))`
			}
			sdJQ += ` | .address | split(":")[0]`

			if !showTransports {
				if stats {
					count, err := script.Echo(sds).JQ(sdJQ).Replace(`"`, "").CountLines()
					if err != nil {
						internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error: %w", err))
					}
					internal.PrintOutput(cmd.Flags(), struct {
						Count int `json:"count"`
					}{Count: count}, fmt.Sprintf("%v\n", count))
					return
				}
				internal.PrintPipe(cmd.Flags(), script.Echo(sds).JQ(sdJQ).Replace(`"`, ""))
				return
			}

			// Get PKs for transport counting
			pks, _ = script.Echo(sds).JQ(sdJQ).Replace(`"`, "").Slice() //nolint:errcheck
		} else {
			// Filter by online status via jq join
			joinedJSON := fmt.Sprintf(`{"sd": %s, "ut": %s}`, sds, uts)

			// Build jq filter with optional country and version conditions
			countryCond := ""
			if country != "" {
				countryCond = ` | select(.geo.country == "` + country + `")`
			}
			versionCond := ""
			if version != "" {
				versionCond = ` | select(.version | startswith("` + version + `"))`
			}

			jqFilter := `
			[ .ut[] | select(.on) | .pk ] as $online
			| .sd[]
			| select((.address | split(":")[0]) as $pk | $pk | IN($online[]))` + countryCond + versionCond + `
			| .address | split(":")[0]
			`

			if !showTransports {
				if stats {
					count, err := script.Echo(joinedJSON).JQ(jqFilter).Replace(`"`, "").CountLines()
					if err != nil {
						internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error: %w", err))
					}
					internal.PrintOutput(cmd.Flags(), struct {
						Count int `json:"count"`
					}{Count: count}, fmt.Sprintf("%v\n", count))
					return
				}
				internal.PrintPipe(cmd.Flags(), script.Echo(joinedJSON).JQ(jqFilter).Replace(`"`, ""))
				return
			}

			// Get PKs for transport counting
			pks, _ = script.Echo(joinedJSON).JQ(jqFilter).Replace(`"`, "").Slice() //nolint:errcheck
		}

		// Show transports mode - fetch TPD and count transports per visor
		tpd, err := clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDirTPD, tpdFullURL), tpdFullURL, cacheFilesAge)
		internal.Catch(cmd.Flags(), err)

		tpByType, err := clirpc.TransportCountsByPK(tpd)
		internal.Catch(cmd.Flags(), err)

		// Build result with transport counts
		type visorInfo struct {
			pk    string
			count int
		}
		var results []visorInfo
		for _, pk := range pks {
			count := tpByType[pk]["total"]
			if count >= minTransports {
				results = append(results, visorInfo{pk: pk, count: count})
			}
		}

		// Sort by transport count descending
		slices.SortFunc(results, func(a, b visorInfo) int {
			return cmp.Compare(b.count, a.count)
		})

		if stats {
			internal.PrintOutput(cmd.Flags(), struct {
				Count int `json:"count"`
			}{Count: len(results)}, fmt.Sprintf("%d\n", len(results)))
			return
		}

		if cliout.JSONMode(cmd) {
			rows := make([]transportRow, 0, len(results))
			for _, r := range results {
				row := transportRow{PK: r.pk, Transports: r.count, Version: verByPK[r.pk]}
				if showByType {
					row.ByType = make(map[string]int)
					for _, t := range types.PreferenceOrder() {
						row.ByType[string(t)] = tpByType[r.pk][string(t)]
					}
				}
				rows = append(rows, row)
			}
			internal.PrintOutput(cmd.Flags(), rows, "")
			return
		}

		if showByType {
			// Stable columns in preference order (stcpr squicr sudph stcp
			// webrtc swsr swtr dmsg), each printed even when zero, so the
			// output is a fixed-width table friendly to awk/graphing.
			order := types.PreferenceOrder()
			for _, r := range results {
				line := fmt.Sprintf("%s total=%d", r.pk, r.count)
				if showVersion {
					line += " version=" + versionOrDash(verByPK[r.pk])
				}
				for _, t := range order {
					line += fmt.Sprintf(" %s=%d", t, tpByType[r.pk][string(t)])
				}
				cmdutil.Println(line)
			}
			return
		}

		for _, r := range results {
			if showVersion {
				cmdutil.Printf("%s %d %s\n", r.pk, r.count, versionOrDash(verByPK[r.pk]))
				continue
			}
			cmdutil.Printf("%s %d\n", r.pk, r.count)
		}
	},
}

// transportRow is one visor of `pv -t --json`.
type transportRow struct {
	PK         string         `json:"pk"`
	Transports int            `json:"transports"`
	Version    string         `json:"version,omitempty"`
	ByType     map[string]int `json:"by_type,omitempty"`
}

// versionsByPK reads the version of each visor from the uptime rows.
func versionsByPK(uts string) (map[string]string, error) {
	var rows []struct {
		PK      string `json:"pk"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(uts), &rows); err != nil {
		return nil, fmt.Errorf("parse uptime data: %w", err)
	}
	versions := make(map[string]string, len(rows))
	for _, r := range rows {
		// "v1.3.34 dirty" is shown without its second word, as one column.
		if f := strings.Fields(r.Version); len(f) > 0 {
			versions[r.PK] = f[0]
		}
	}
	return versions, nil
}

// versionOrDash renders a missing version as "-" so the column stays aligned
// and a gap is visibly a gap: TPD has no uptime row for a visor it has not
// heard from, which is not the same as that visor reporting no version.
func versionOrDash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}
