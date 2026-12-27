// Package cliut cmd/skywire-cli/commands/ut/root.go c4-vis-cli
package cliut

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/cmd/skywire-cli/cliuptime"
	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
)

// cacheDirHost names the cache directory of a service URL.
func cacheDirHost(serviceURL string) string {
	u, err := url.Parse(serviceURL)
	if err != nil || u.Host == "" {
		return ""
	}
	// "host:port" is no file name on Windows.
	return strings.ReplaceAll(u.Host, ":", "_")
}

// cacheDirPath returns the user's cache directory for a service URL. The shared
// temporary directory is not used, as another user could put a link there.
func cacheDirPath(serviceURL string) string {
	host := cacheDirHost(serviceURL)
	base, err := os.UserCacheDir()
	if err != nil || host == "" {
		return ""
	}
	return filepath.Join(base, "skywire-cli", host)
}

// cacheDirChosen is the directory given with the flag, or the one of the
// server that is asked.
func cacheDirChosen(flags *pflag.FlagSet, flag, dir, serviceURL string) string {
	if flags.Changed(flag) {
		return dir
	}
	return cacheDirPath(serviceURL)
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

// writeCacheJSON mirrors a fetched response body to the on-disk JSON path
// resolved by cacheFile. The bbolt singleton cache used by
// FetchCachedServiceURL is opaque to outside tools, so without this mirror
// the --cdu / --cdt flags only flip caching on; the literal "<dir>/<name>.json"
// the flag's documentation describes never gets written. Best-effort: write
// errors are silently ignored so a non-writable cache dir never breaks the
// query itself.
func writeCacheJSON(path, body string) {
	if path == "" || body == "" {
		return
	}
	// The rename keeps a script from reading half a file.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return
	}
	_, err = f.WriteString(body)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name()) //nolint:errcheck
	}
}

// keysWithin drops the uptime rows of visors with more than most transports.
func keysWithin(uts string, tpCount map[string]int, most int) (string, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(uts), &rows); err != nil {
		return "", fmt.Errorf("failed to parse UT data: %w", err)
	}
	kept := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		var visor struct {
			PK string `json:"pk"`
		}
		if err := json.Unmarshal(row, &visor); err != nil {
			return "", fmt.Errorf("failed to parse UT data: %w", err)
		}
		if tpCount[visor.PK] <= most {
			kept = append(kept, row)
		}
	}
	out, err := json.Marshal(kept)
	return string(out), err
}

// dayReachedJQ is the test for a day that reaches minimum percent. Zero still leaves
// out the days without any uptime.
func dayReachedJQ(minimum int) string {
	if minimum <= 0 {
		return fmt.Sprintf("(.value | tonumber > %d)", minimum)
	}
	return fmt.Sprintf("(.value | tonumber >= %d)", minimum)
}

// getDeployment returns the production deployment config
func getDeployment() deployment.Services {
	return deployment.Prod
}

// RootCmd is utCmd
var RootCmd = utCmd

var (
	pk            string
	online        bool
	stats         bool
	moreStats     bool
	utURL         string
	tpdURL        string
	cacheDirUT    string
	cacheDirTPD   string
	cacheFilesAge int
	versionFilter string
	minVersion    string
	listVersions  bool
	maxTP         int
	dateFilter    string
)

var minUT int

func init() {
	dep := getDeployment()

	utCmd.Flags().StringVarP(&pk, "pk", "k", "", "check uptime for the specified key")
	utCmd.Flags().BoolVarP(&online, "on", "o", false, "list currently online visors")
	utCmd.Flags().BoolVarP(&stats, "stats", "s", false, "count the number of results")
	utCmd.Flags().BoolVarP(&moreStats, "stats2", "t", false, "with --on: tally online visors by version instead of listing PKs")
	utCmd.Flags().IntVarP(&minUT, "min", "n", 75, "list visors meeting minimum uptime percentage\n\r")
	utCmd.Flags().StringVar(&cacheDirUT, "cdu", cacheDirPath(dep.TransportDiscovery), "UT cache dir (\"\" to disable)\n\r")
	utCmd.Flags().StringVar(&cacheDirTPD, "cdt", cacheDirPath(dep.TransportDiscovery), "TPD cache dir (\"\" to disable)\n\r")
	for _, flag := range []string{"cdu", "cdt"} {
		// The help must not show the home directory of whoever built the docs.
		utCmd.Flags().Lookup(flag).DefValue = filepath.ToSlash(filepath.Join("<user cache dir>", "skywire-cli", cacheDirHost(dep.TransportDiscovery)))
	}
	utCmd.Flags().IntVarP(&cacheFilesAge, "cfa", "m", 5, "update cache files if older than n minutes\n\r")
	utCmd.Flags().StringVarP(&utURL, "url", "u", dep.TransportDiscovery, "specify alternative (TPD-integrated) uptime tracker url\n\r")
	// --uturl is a hidden alias for --url, matching the flag name `skywire cli
	// sd` uses for the same discovery. Lets the two discovery commands' URL
	// flags be spelled the same way without breaking the older --url / -u form.
	utCmd.Flags().StringVar(&utURL, "uturl", dep.TransportDiscovery, "(alias for --url) TPD-integrated uptime tracker url")
	utCmd.Flags().MarkHidden("uturl") //nolint:errcheck,gosec
	utCmd.Flags().StringVar(&tpdURL, "tpdurl", dep.TransportDiscovery, "transport discovery url")
	utCmd.Flags().StringVarP(&versionFilter, "version", "v", "", "filter visors by exact version")
	utCmd.Flags().StringVar(&minVersion, "min-version", "", "filter visors with version >= specified (e.g. v1.3.34)")
	utCmd.Flags().BoolVarP(&listVersions, "list-versions", "l", false, "list PKs with their versions")
	utCmd.Flags().IntVar(&maxTP, "max-tp", -1, "filter visors with at most N transports (fetches TPD data)")
	utCmd.Flags().StringVar(&dateFilter, "date", "", "only output uptime for this date (YYYY-MM-DD); reduces 7-day response to a single day")
	utCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	clirpc.RegisterFetchFlags(utCmd)
}

var utCmd = &cobra.Command{
	Use:   "ut",
	Short: "Query uptime tracker",
	Long: fmt.Sprintf(`Query the TPD-integrated uptime tracker.

  %v/uptimes?v=v3

Bare 'ut' reports per-day uptime percentages from the transport-discovery
integrated endpoint. The same uptime data is published by every discovery;
subcommands query the other sources with an identical output/flag shape:

  ut sd     service-discovery integrated /uptimes
  ut mdisc  dmsg-discovery integrated /uptimes (most accurate 'reachable via dmsg')
  ut tpd    transport-discovery integrated /uptimes (feeds the rewards pipeline)

Check the local visor's daily uptime percent with:

  $ skywire cli ut -n0 -k $(skywire cli visor pk)

Set the cache dir to "" to avoid using cache files.`, getDeployment().TransportDiscovery),
	Run: func(cmd *cobra.Command, _ []string) {
		// Build full URLs. Online-status callers (-o / -os / -ot) read only
		// the .on / .version fields, so fetch the days=1 window instead of the
		// 30-day daily bitmap for every visor — the .on flag is present in
		// every window, so pulling 30 days of per-visor daily data is pure
		// over-fetch. The wide window is only needed for the daily-percentage
		// table (the default output) and its reward.sh disk mirror.
		utDays := 30
		if online {
			utDays = 1
		}
		utFullURL := clirpc.IntegratedUptimeURLDays(utURL, utDays)
		tpdFullURL := clirpc.TransportCountsURL(tpdURL)

		// Resolve cache file paths up-front so we can mirror response bodies
		// to them after fetch. FetchCachedServiceURL only treats the path as
		// a "caching enabled" flag; the actual cache lives in a separate
		// bbolt DB at clicache.DefaultPath. Without this mirror, --cdu /dir
		// never produces /dir/uptimes.json, silently breaking legacy
		// consumers (e.g. the embedded reward.sh that jq-slices a per-day
		// view from hist/uptimes.json — without the file, ${date}_ut.json
		// comes out empty and ParseHistoricUptimeData freezes the
		// version-history chart on the last good day).
		utCacheFile := cacheFile(cacheDirChosen(cmd.Flags(), "cdu", cacheDirUT, utURL), utFullURL)
		uts, err := clirpc.FetchCachedService(cmd.Flags(), utCacheFile, utFullURL, cacheFilesAge)
		internal.Catch(cmd.Flags(), err)
		// Only mirror the full days=30 payload to disk. The disk-cache name is
		// keyed on the URL path alone (/uptimes -> uptimes.json), so a days=1
		// online fetch would otherwise overwrite the daily table that reward.sh
		// reads from the same file.
		if !online {
			writeCacheJSON(utCacheFile, uts)
		}

		// Drop the visors above --max-tp before any output is chosen.
		if maxTP >= 0 {
			tpdCacheFile := cacheFile(cacheDirChosen(cmd.Flags(), "cdt", cacheDirTPD, tpdURL), tpdFullURL)
			tpd, err := clirpc.FetchCachedService(cmd.Flags(), tpdCacheFile, tpdFullURL, cacheFilesAge)
			internal.Catch(cmd.Flags(), err)
			writeCacheJSON(tpdCacheFile, tpd)
			countsByPK, err := clirpc.TransportCountsByPK(tpd)
			internal.Catch(cmd.Flags(), err)
			tpCount := make(map[string]int)
			for pk, byType := range countsByPK {
				tpCount[pk] = byType["total"]
			}
			uts, err = keysWithin(uts, tpCount, maxTP)
			internal.Catch(cmd.Flags(), err)
		}

		// Build the base selector based on online flag
		baseSelector := ".[]"
		if online {
			baseSelector = ".[] | select(.on)"
		}

		// Helper to parse version string like "v1.3.34", "v1.3.34 dirty",
		// or a git-describe build "v1.3.92-0-c190075ad0a7".
		parseVersion := func(v string) (major, minor, patch int, ok bool) {
			if v == "" {
				return 0, 0, 0, false
			}
			// Remove "v" prefix and any build/commit suffix. Cut at the
			// first space OR hyphen so the trailing "-<n>-g<commit>" of a
			// git-describe version doesn't make the patch segment
			// unparseable (which previously dropped every -suffixed build
			// from --min-version results).
			v = strings.TrimPrefix(v, "v")
			if idx := strings.IndexAny(v, " -"); idx != -1 {
				v = v[:idx]
			}
			parts := strings.Split(v, ".")
			if len(parts) < 3 {
				return 0, 0, 0, false
			}
			var err error
			major, err = strconv.Atoi(parts[0])
			if err != nil {
				return 0, 0, 0, false
			}
			minor, err = strconv.Atoi(parts[1])
			if err != nil {
				return 0, 0, 0, false
			}
			patch, err = strconv.Atoi(parts[2])
			if err != nil {
				return 0, 0, 0, false
			}
			return major, minor, patch, true
		}

		// Helper to check if version a >= version b
		versionGTE := func(a, b string) bool {
			aMaj, aMin, aPatch, aOK := parseVersion(a)
			bMaj, bMin, bPatch, bOK := parseVersion(b)
			if !aOK || !bOK {
				return false
			}
			if aMaj != bMaj {
				return aMaj > bMaj
			}
			if aMin != bMin {
				return aMin > bMin
			}
			return aPatch >= bPatch
		}

		// Handle min-version filter
		if minVersion != "" {
			// Parse UT data to filter by version
			type utEntry struct {
				PK      string `json:"pk"`
				On      bool   `json:"on"`
				Version string `json:"version"`
			}
			var utEntries []utEntry
			if err := json.Unmarshal([]byte(uts), &utEntries); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to parse UT data: %w", err))
			}

			var keys []string
			for _, e := range utEntries {
				if online && !e.On {
					continue
				}
				if !versionGTE(e.Version, minVersion) {
					continue
				}
				if pk != "" && !strings.Contains(e.PK, pk) {
					continue
				}
				keys = append(keys, e.PK)
			}
			if stats {
				label := "visors"
				if online {
					label = "online visors"
				}
				internal.PrintOutput(cmd.Flags(), fmt.Sprintf("%d %s with version >= %s\n", len(keys), label, minVersion), fmt.Sprintf("%d %s with version >= %s\n", len(keys), label, minVersion))
				return
			}
			for _, k := range keys {
				internal.PrintOutput(cmd.Flags(), k+"\n", k+"\n")
			}
			return
		}

		// Handle exact version filter
		if versionFilter != "" {
			versionSelector := baseSelector + " | select(.version == \"" + versionFilter + "\")"
			keys, _ := script.Echo(uts).JQ(versionSelector+" | .pk").Match(pk).Replace("\"", "").Slice() //nolint:errcheck
			if stats {
				label := "visors"
				if online {
					label = "online visors"
				}
				internal.PrintOutput(cmd.Flags(), fmt.Sprintf("%d %s with version %s\n", len(keys), label, versionFilter), fmt.Sprintf("%d %s with version %s\n", len(keys), label, versionFilter))
				return
			}
			if listVersions {
				for _, k := range keys {
					cmdutil.Printf("%s %s\n", k, versionFilter)
				}
				return
			}
			for _, i := range keys {
				internal.PrintOutput(cmd.Flags(), i+"\n", i+"\n")
			}
			return
		}

		// Handle list-versions flag (without version filter)
		if listVersions {
			if stats {
				internal.PrintPipe(cmd.Flags(), script.Echo(uts).JQ(baseSelector+" | .version").Freq().Replace("\"", ""))
				return
			}
			internal.PrintPipe(cmd.Flags(), script.Echo(uts).JQ(baseSelector+" | \"\\(.pk) \\(.version)\"").Match(pk).Replace("\"", ""))
			return
		}

		if online {
			utKeysOnline, _ := script.Echo(uts).JQ(".[] | select(.on) | .pk").Match(pk).Replace("\"", "").Slice() //nolint:errcheck

			if stats {
				internal.PrintOutput(cmd.Flags(), fmt.Sprintf("%d visors online\n", len(utKeysOnline)), fmt.Sprintf("%d visors online\n", len(utKeysOnline)))
				return
			}
			if moreStats {
				internal.PrintPipe(cmd.Flags(), script.Echo(uts).JQ(".[] | select(.on) | .version").Freq().Replace("\"", ""))
				return
			}
			for _, i := range utKeysOnline {
				internal.PrintOutput(cmd.Flags(), i+"\n", i+"\n")
			}
			return
		}
		if stats {
			reached := ""
			if cmd.Flags().Changed("min") {
				reached = " | select(any((.daily // {}) | to_entries[]; " + dayReachedJQ(minUT) + "))"
			}
			keys, _ := script.Echo(uts).JQ(".[]"+reached+" | .pk").Match(pk).Replace("\"", "").Slice() //nolint:errcheck
			internal.PrintOutput(cmd.Flags(), fmt.Sprintf("%d visors\n", len(keys)), fmt.Sprintf("%d visors\n", len(keys)))
			return
		}
		if moreStats {
			internal.PrintPipe(cmd.Flags(), script.Echo(uts).JQ(".[] | .version").Freq().Replace("\"", ""))
			return
		}

		if pk != "" {
			var listed []struct {
				PK string `json:"pk"`
				On bool   `json:"on"`
			}
			if err := json.Unmarshal([]byte(uts), &listed); err == nil {
				matched := false
				for _, e := range listed {
					if !strings.Contains(e.PK, pk) {
						continue
					}
					matched = true
					if !e.On {
						fmt.Fprintf(cmd.ErrOrStderr(), "%s on=no\n", e.PK) //nolint:errcheck,gosec
					}
				}
				if !matched {
					fmt.Fprintln(cmd.ErrOrStderr(), cliuptime.UptimeNotListedMessage(pk)) //nolint:errcheck,gosec
					return
				}
			}
		}

		dailyFilter := ""
		if dateFilter != "" {
			dailyFilter = " | select(.key == \"" + dateFilter + "\")"
		}
		internal.PrintPipe(cmd.Flags(), script.Echo(uts).JQ(".[] | \"\\(.pk) \\((.daily // {}) | to_entries[]"+dailyFilter+" | select("+dayReachedJQ(minUT)+") | \"\\(.key) \\(.value)\")\"").Match(pk).Replace("\"", ""))
	},
}
