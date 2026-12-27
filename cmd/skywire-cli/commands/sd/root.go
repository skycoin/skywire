// Package clisd cmd/skywire-cli/commands/sd/root.go c4-vis-cli
package clisd

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	pterm "github.com/skycoin/skywire/cmd/skywire-cli/cliutil/pterm"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/servicedisc"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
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

var (
	sdURL          string
	tpdURL         string
	utURL          string
	cacheDirSD     string
	cacheDirTPD    string
	cacheDirUT     string
	cacheFilesAge  int
	country        string
	version        string
	minTransports  int
	noFilterOnline bool
	jsonOutput     bool
)

func init() {
	dep := getDeployment()

	RootCmd.Flags().StringVarP(&sdURL, "sdurl", "a", dep.ServiceDiscovery, "service discovery url")
	RootCmd.Flags().StringVarP(&tpdURL, "tpdurl", "b", dep.TransportDiscovery, "transport discovery url")
	RootCmd.Flags().StringVarP(&utURL, "uturl", "w", dep.TransportDiscovery, "TPD-integrated uptime tracker url")
	RootCmd.Flags().StringVar(&cacheDirSD, "cds", cacheDirPath(dep.ServiceDiscovery), "SD cache dir (\"\" to disable)")
	RootCmd.Flags().StringVar(&cacheDirTPD, "cdt", cacheDirPath(dep.TransportDiscovery), "TPD cache dir (\"\" to disable)")
	RootCmd.Flags().StringVar(&cacheDirUT, "cdu", cacheDirPath(dep.TransportDiscovery), "UT cache dir (\"\" to disable)")
	RootCmd.Flags().IntVarP(&cacheFilesAge, "cfa", "m", 5, "update cache files if older than n minutes")
	RootCmd.Flags().StringVarP(&country, "country", "c", "", "filter by country code")
	RootCmd.Flags().StringVarP(&version, "version", "e", "", "filter by version")
	RootCmd.Flags().IntVarP(&minTransports, "min", "n", 0, "filter by minimum transport count")
	RootCmd.Flags().BoolVarP(&noFilterOnline, "noton", "o", false, "do not filter by online status in UT")
	RootCmd.Flags().BoolVar(&jsonOutput, internal.JSONString, false, "print output in json")
	RootCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	clirpc.RegisterFetchFlags(RootCmd)

	// SD's integrated /uptimes endpoint is consumed via
	// `skywire cli ut sd` — see cmd/skywire-cli/commands/ut/sd.go.
	// Putting it there groups every uptime source (sd / mdisc / tpd /
	// ut-service) under the same parent so operators can tab-complete
	// between them without remembering which discovery hosts what.
}

// RootCmd contains commands that interact with service discovery
var RootCmd = &cobra.Command{
	Use:   "sd",
	Short: "Service discovery network statistics",
	Long: fmt.Sprintf(`Display combined service discovery and transport statistics.

Combines data from:
- Service Discovery: %v/api/services (proxy / vpn / visor entries)
- Transport Discovery: %v/all-transports/per-key-stats (transport counts by type)
- Uptime Tracker: online/offline status (color-coded rows)

Shows public keys with their advertised services and transport counts by
type (stcpr/squicr/sudph/stcp/webrtc/swsr/swtr/dmsg). Filter with --country, --version, --min
(minimum transport count); --noton keeps offline/not-in-UT visors. --json
emits the combined rows as machine-readable output.`,
		getDeployment().ServiceDiscovery,
		getDeployment().TransportDiscovery),
	Run: func(cmd *cobra.Command, _ []string) {
		// Build full URLs with endpoints
		sdProxyURL := sdURL + "/api/services?type=" + servicedisc.ServiceTypeProxy
		sdVpnURL := sdURL + "/api/services?type=" + servicedisc.ServiceTypeVPN
		sdVisorURL := sdURL + "/api/services?type=" + servicedisc.ServiceTypeVisor
		tpdFullURL := clirpc.TransportCountsURL(tpdURL)
		utFullURL := clirpc.IntegratedUptimeURLDays(utURL, 1)

		// A failed fetch must not look like an empty network.
		fetch := func(cacheDir, fullURL string) string {
			body, err := clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDir, fullURL), fullURL, cacheFilesAge)
			internal.Catch(cmd.Flags(), err)
			return body
		}

		// Fetch service discovery data for all service types
		proxyData := fetch(cacheDirSD, sdProxyURL)
		vpnData := fetch(cacheDirSD, sdVpnURL)
		visorData := fetch(cacheDirSD, sdVisorURL)

		// Fetch transport discovery data
		tpdData := fetch(cacheDirTPD, tpdFullURL)

		// Parse service discovery data
		type sdEntry struct {
			Address string `json:"address"`
			Geo     struct {
				Country string `json:"country"`
			} `json:"geo"`
			Version string `json:"version"`
		}

		var proxyEntries, vpnEntries, visorEntries []sdEntry
		internal.Catch(cmd.Flags(), json.Unmarshal([]byte(proxyData), &proxyEntries))
		internal.Catch(cmd.Flags(), json.Unmarshal([]byte(vpnData), &vpnEntries))
		internal.Catch(cmd.Flags(), json.Unmarshal([]byte(visorData), &visorEntries))

		// Build service map by public key
		type serviceInfo struct {
			PK        string
			DisplayPK string
			Country   string
			Version   string
			Services  []string
		}
		serviceMap := make(map[string]*serviceInfo)

		for _, e := range proxyEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			if serviceMap[pk] == nil {
				serviceMap[pk] = &serviceInfo{PK: pk, Country: e.Geo.Country, Version: e.Version}
			}
			serviceMap[pk].Services = append(serviceMap[pk].Services, "proxy")
		}

		for _, e := range vpnEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			if serviceMap[pk] == nil {
				serviceMap[pk] = &serviceInfo{PK: pk, Country: e.Geo.Country, Version: e.Version}
			}
			serviceMap[pk].Services = append(serviceMap[pk].Services, "vpn")
			if serviceMap[pk].Country == "" {
				serviceMap[pk].Country = e.Geo.Country
			}
			if serviceMap[pk].Version == "" {
				serviceMap[pk].Version = e.Version
			}
		}

		for _, e := range visorEntries {
			pk, _, _ := strings.Cut(e.Address, ":")
			if serviceMap[pk] == nil {
				serviceMap[pk] = &serviceInfo{PK: pk, DisplayPK: e.Address, Country: e.Geo.Country, Version: e.Version}
			} else if serviceMap[pk].DisplayPK == "" {
				serviceMap[pk].DisplayPK = e.Address
			}
			serviceMap[pk].Services = append(serviceMap[pk].Services, "visor")
			if serviceMap[pk].Country == "" {
				serviceMap[pk].Country = e.Geo.Country
			}
			if serviceMap[pk].Version == "" {
				serviceMap[pk].Version = e.Version
			}
		}

		// Always fetch UT data for status tracking
		utData, utErr := clirpc.FetchCachedService(cmd.Flags(), cacheFile(cacheDirUT, utFullURL), utFullURL, cacheFilesAge)

		type utEntry struct {
			PK string `json:"pk"`
			On bool   `json:"on"`
		}

		var utEntries []utEntry
		if utErr == nil {
			utErr = json.Unmarshal([]byte(utData), &utEntries)
		}
		if utErr != nil {
			utErr = fmt.Errorf("uptime tracker: %w", utErr)
			if !noFilterOnline {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("%w (use --noton to list without the online status)", utErr))
			}
			fmt.Fprintf(cmdutil.Stderr(), "online status unknown: %v\n", utErr) //nolint:errcheck,gosec
		}

		// Build online/offline status maps
		// utStatus: "online", "offline", or "" (not in UT)
		utStatus := make(map[string]string)
		for _, ut := range utEntries {
			if ut.On {
				utStatus[ut.PK] = "online"
			} else {
				utStatus[ut.PK] = "offline"
			}
		}

		// Filter by online status if requested
		if !noFilterOnline {
			for pk := range serviceMap {
				if utStatus[pk] != "online" {
					delete(serviceMap, pk)
				}
			}
		}

		// Parse transport data and count transports per key
		countsByPK, err := clirpc.TransportCountsByPK(tpdData)
		internal.Catch(cmd.Flags(), err)

		// Count transports per key by type. Every known type gets a column
		// (tptypes.Known), so a new type cannot hide inside the total again.
		tpCountMap := make(map[string]*transportCounts)
		other := false

		for pk, byType := range countsByPK {
			tpCountMap[pk] = &transportCounts{}
			for typ, n := range byType {
				if typ != "total" && !tpCountMap[pk].add(tptypes.Type(typ), n) {
					other = true
				}
			}
		}

		// Combine data
		type networkEntry struct {
			PK       string `json:"pk"`
			Country  string `json:"country,omitempty"`
			Version  string `json:"version,omitempty"`
			Services string `json:"services,omitempty"`
			transportCounts
			UTStatus string `json:"ut_status,omitempty"` // "online", "offline", or "" (not in UT)
		}

		entries := []networkEntry{}

		// Add all keys from service discovery
		for pk, info := range serviceMap {
			services := strings.Join(info.Services, ",")
			counts := tpCountMap[pk]
			if counts == nil {
				counts = &transportCounts{}
			}

			// Apply filters
			if country != "" && info.Country != country {
				continue
			}
			if version != "" && info.Version != version {
				continue
			}
			if minTransports > 0 && counts.Total < minTransports {
				continue
			}

			displayPK := pk
			if info.DisplayPK != "" {
				displayPK = info.DisplayPK
			}

			entries = append(entries, networkEntry{
				PK:              displayPK,
				Country:         info.Country,
				Version:         info.Version,
				Services:        services,
				transportCounts: *counts,
				UTStatus:        utStatus[pk],
			})
		}

		// Add keys that have transports but not in service discovery
		for pk, counts := range tpCountMap {
			if serviceMap[pk] != nil {
				continue // Already added
			}
			if country != "" || version != "" {
				continue // Known only from the service entry
			}

			// Filter by online status if requested (for non-SD entries too)
			if !noFilterOnline && utStatus[pk] != "online" {
				continue
			}

			// Apply filters
			if minTransports > 0 && counts.Total < minTransports {
				continue
			}

			entries = append(entries, networkEntry{
				PK:              pk,
				transportCounts: *counts,
				UTStatus:        utStatus[pk],
			})
		}

		// Sort by total transport count (descending)
		slices.SortFunc(entries, func(a, b networkEntry) int {
			return cmp.Compare(b.Total, a.Total)
		})

		// Output
		if jsonOutput {
			internal.PrintOutput(cmd.Flags(), entries, "")
			return
		}

		// Print legend
		cmdutil.Printf("Legend: %s %s %s\n\n",
			pterm.Red("*offline"),
			pterm.BgRed.Sprint(pterm.White("*not in UT")),
			pterm.BgRed.Sprint(pterm.Black("*online <2 transports")))

		// Use tabwriter for alignment
		var b bytes.Buffer
		w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', tabwriter.TabIndent)

		// Write all entries to tabwriter first
		fmt.Fprintln(w, "pk\tcountry\tversion\tservices\t"+transportColumns(other)+"\ttotal") //nolint:errcheck,gosec

		for _, e := range entries {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\n", //nolint:errcheck,gosec
				e.PK, e.Country, e.Version, e.Services, e.row(other), e.Total)
		}

		w.Flush() //nolint:errcheck,gosec

		// Now print each line with color coding
		lines := strings.Split(b.String(), "\n")
		for i, line := range lines {
			if line == "" {
				continue
			}

			// First line is header - print without color
			if i == 0 {
				cmdutil.Println(line)
				continue
			}

			// Get the corresponding entry (i-1 because of header)
			entryIdx := i - 1
			if entryIdx >= len(entries) {
				cmdutil.Println(line)
				continue
			}

			e := entries[entryIdx]
			realTransports := e.direct() // every direct type; dmsg is a relay

			// Color coding:
			// - Red text: offline visors
			// - White text on red background: visors not in UT
			// - Black text on red background: online but fewer than 2 direct transports
			switch {
			case e.UTStatus == "":
				// Not in UT: white text on red background
				cmdutil.Println(pterm.BgRed.Sprint(pterm.White(line)))
			case e.UTStatus == "offline":
				// Offline: red text
				cmdutil.Println(pterm.Red(line))
			case e.UTStatus == "online" && realTransports < 2:
				// Online but fewer than 2 real transports: black text on red background
				cmdutil.Println(pterm.BgRed.Sprint(pterm.Black(line)))
			default:
				// Normal: no color
				cmdutil.Println(line)
			}
		}
	},
}
