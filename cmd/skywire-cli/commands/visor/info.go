// Package clivisor cmd/skywire-cli/commands/visor/info.go c4-vis-cli
package clivisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/cmd/skywire-cli/cliutil/livetui"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/uptimestats"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var path string
var pkg bool
var summaryLive bool

func init() {
	RootCmd.AddCommand(pkCmd)
	pkCmd.Flags().StringVarP(&path, "input", "i", "", "path of input config file.")
	pkCmd.Flags().BoolVarP(&pkg, "pkg", "p", false, "read from the config of the installed package")
	pkCmd.AddCommand(pkDNSLabelCmd)
	summaryCmd.Flags().BoolVarP(&summaryLive, "live", "L", false, "live-refresh mode (TUI, 1s tick); shows Time Online incrementing and uptime graphs updating in place")
	RootCmd.AddCommand(summaryCmd)
	RootCmd.AddCommand(readyCmd)
	RootCmd.AddCommand(buildInfoCmd)
	RootCmd.AddCommand(portsCmd)
	dmsgServersCmd.Flags().BoolVarP(&dmsgServersLive, "live", "L", false, "live-refresh mode (TUI, 1s tick); shows DMSG server latencies updating in place")
	RootCmd.AddCommand(dmsgServersCmd)
	RootCmd.AddCommand(runtimeLogsCmd)
	RootCmd.AddCommand(runtimeStatsCmd)
}

var pkCmd = &cobra.Command{
	Use:   "pk",
	Short: "Public key of the visor",
	Long:  "\n  Public key of the visor",
	Run: func(cmd *cobra.Command, _ []string) {
		if pkg {
			path = visorconfig.SkywireConfig()
		}
		var outputPK string
		if path != "" {
			conf, err := visorconfig.ReadFile(path)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Failed to read config: %v", err))
			}
			outputPK = conf.PK.Hex()
		} else {
			rpcClient, err := clirpc.Client(cmd.Flags())
			if err != nil {
				cmdutil.Exit(1)
			}
			overview, err := rpcClient.Overview()
			if err != nil {
				internal.PrintFatalRPCError(cmd.Flags(), err)
			}
			outputPK = overview.PubKey.Hex() + "\n"
		}
		internal.PrintOutput(cmd.Flags(), strings.TrimSuffix(outputPK, "\n"), outputPK)
	},
}

// pkDNSLabelCmd converts a PK between its hex (66 chars) and base32
// DNS-label (53 chars) forms. The base32 form is what skynet URLs
// must use — hex overflows DNS-label and X.509 CN limits and breaks
// HTTPS via the resolver's TLS-MITM mode.
var pkDNSLabelCmd = &cobra.Command{
	Use:   "dnslabel [hex-or-base32-pk]",
	Short: "Convert a PK to/from its skynet-URL DNS-label form (base32)",
	Long: `Convert a public key between its hex and base32 DNS-label forms.

With no argument: prints the local visor's PK as a base32 DNS label.
With one argument: detects the form and prints the other.

  hex (66 chars)   →  base32 (53 chars, DNS-label-safe, used in URLs)
  base32 (53)      →  hex (66, used everywhere else in skywire)`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		var pk cipher.PubKey
		if len(args) == 1 {
			in := args[0]
			switch len(in) {
			case 66:
				if err := pk.Set(in); err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid hex PK: %w", err))
				}
				out := pk.DNSLabel()
				internal.PrintOutput(cmd.Flags(), out, out+"\n")
			case cipher.PubKeyDNSLabelLen:
				decoded, err := cipher.ParseDNSLabel(in)
				if err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid base32 PK: %w", err))
				}
				out := decoded.Hex()
				internal.PrintOutput(cmd.Flags(), out, out+"\n")
			default:
				internal.PrintFatalError(cmd.Flags(),
					fmt.Errorf("input %q has length %d; expected 66 (hex) or 53 (base32)", in, len(in)))
			}
			return
		}
		// No arg — query the running visor.
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		overview, err := rpcClient.Overview()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}
		out := overview.PubKey.DNSLabel()
		internal.PrintOutput(cmd.Flags(), out, out+"\n")
	},
}

var summaryCmd = &cobra.Command{
	Use:   "info",
	Short: "Summary of visor info",
	Long:  "Summary of visor info",
	Run: func(cmd *cobra.Command, _ []string) {
		// --live: hand off to the livetui watcher and stay in a
		// TUI loop until the user quits. Refresh callback
		// re-fetches the summary on each tick, so "Time Online"
		// increments and the 24h rolling-uptime graphs update.
		if summaryLive {
			refresh, err := clirpc.LiveRender(cmd.Flags(), buildSummaryMessage)
			if err != nil {
				cmdutil.Exit(1)
			}
			err = livetui.Run(refresh, livetui.Options{
				Title:    "skywire cli visor info",
				Interval: time.Second,
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			return
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		msg, summary, arSelf, err := buildSummaryMessageWithData(rpcClient)
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}

		hvPKs := make([]string, 0, len(summary.Overview.Hypervisors))
		for _, pk := range summary.Overview.Hypervisors {
			hvPKs = append(hvPKs, pk.String())
		}
		connectedHvPKs := make([]string, 0, len(summary.Overview.ConnectedHypervisor))
		for _, pk := range summary.Overview.ConnectedHypervisor {
			connectedHvPKs = append(connectedHvPKs, pk.String())
		}
		outputJSON := struct {
			PublicKey            string                       `json:"public_key"`
			Hostname             string                       `json:"hostname,omitempty"`
			SymmetricNAT         bool                         `json:"symmetric_nat"`
			LocalIP              string                       `json:"local_ip"`
			PublicIP             string                       `json:"public_ip"`
			CountryCode          string                       `json:"country_code,omitempty"`
			RegionName           string                       `json:"region_name,omitempty"`
			CityName             string                       `json:"city_name,omitempty"`
			DMSGServers          []visorapi.DMSGServerInfo    `json:"dmsg_servers"`
			DmsgLatency          string                       `json:"dmsg_latency"`
			VisorVersion         string                       `json:"visor_version"`
			ConfigVersion        string                       `json:"config_version"`
			UptimeTracker        string                       `json:"uptime_tracker"`
			TimeOnline           float64                      `json:"time_online"`
			BuildTag             string                       `json:"build_tag"`
			ARRegistration       *visorapi.ARSelfRegistration `json:"ar_registration,omitempty"`
			Hypervisor           bool                         `json:"is_hypervisor"`
			HypervisorAddr       string                       `json:"hypervisor_addr,omitempty"`
			Hypervisors          []string                     `json:"hypervisors,omitempty"`
			ConnectedHypervisors []string                     `json:"connected_hypervisors,omitempty"`
		}{
			PublicKey:            summary.Overview.PubKey.String(),
			Hostname:             summary.Overview.Hostname,
			SymmetricNAT:         summary.Overview.SymmetricNAT,
			LocalIP:              summary.Overview.LocalIP,
			PublicIP:             summary.Overview.PublicIP,
			CountryCode:          summary.Overview.CountryCode,
			RegionName:           summary.Overview.RegionName,
			CityName:             summary.Overview.CityName,
			DMSGServers:          summary.DMSGServers,
			DmsgLatency:          dmsgLatency(summary),
			VisorVersion:         summary.Overview.BuildInfo.Version,
			ConfigVersion:        summary.ConfigVersion,
			UptimeTracker:        summary.Health.ServicesHealth,
			TimeOnline:           summary.Uptime,
			BuildTag:             summary.BuildTag,
			ARRegistration:       arSelf,
			Hypervisor:           summary.Hypervisor,
			HypervisorAddr:       summary.HypervisorAddr,
			Hypervisors:          hvPKs,
			ConnectedHypervisors: connectedHvPKs,
		}
		internal.PrintOutput(cmd.Flags(), outputJSON, msg)
	},
}

var readyCmd = &cobra.Command{
	Use:   "ready",
	Short: "Wait for visor startup to complete",
	Long:  "Polls the visor and exits once startup is complete.\nUseful in scripts and systemd ExecStartPost.",
	Run: func(cmd *cobra.Command, _ []string) {
		timeout := 3 * time.Minute
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			rpcClient, err := clirpc.Client(cmd.Flags())
			if err != nil {
				time.Sleep(2 * time.Second)
				continue
			}
			if rpcClient.StartupComplete() {
				internal.PrintOutput(cmd.Flags(), "ready\n", "ready\n")
				return
			}
			time.Sleep(2 * time.Second)
		}
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("visor startup not complete after %v", timeout))
	},
}

var buildInfoCmd = &cobra.Command{
	Use:   "ver",
	Short: "Version and build info",
	Long:  "\n  Version and build info",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		overview, err := rpcClient.Overview()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}
		buildInfo := overview.BuildInfo
		msg := fmt.Sprintf("Version %q built on %q against commit %q\n", buildInfo.Version, buildInfo.Date, buildInfo.Commit)
		internal.PrintOutput(cmd.Flags(), buildInfo, msg)
	},
}

var portsCmd = &cobra.Command{
	Use:   "ports",
	Short: "List of Ports",
	Long:  "\n  List of all ports used by visor services and apps",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		ports, err := rpcClient.Ports()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}
		msg := "+-------------------------------------------+\n"
		msg += fmt.Sprintf("| %-21s | %-7s | %-7s |\n", "App/Service", "Type", "Port")
		msg += "|-------------------------------------------|\n"

		portsName := make([]string, 0, len(ports))
		for portName := range ports {
			portsName = append(portsName, portName)
		}
		slices.Sort(portsName)

		for _, portName := range portsName {
			msg += fmt.Sprintf("| %-21s | %-7s | %7s |\n", portName, ports[portName].Type, ports[portName].Port)
		}

		msg += "|===========================================|\n"
		msg += "| SKYNET: connection between apps and visor |\n"
		msg += "| DMSG: connection by dmsg service          |\n"
		msg += "+-------------------------------------------+\n"
		internal.PrintOutput(cmd.Flags(), ports, msg)
	},
}

var dmsgServersLive bool

var dmsgServersCmd = &cobra.Command{
	Use:   "dmsg-servers",
	Short: "List connected DMSG servers with latencies",
	Long:  "List of connected DMSG servers sorted by latency (lowest first)",
	Run: func(cmd *cobra.Command, _ []string) {
		if dmsgServersLive {
			refresh, err := clirpc.LiveRender(cmd.Flags(), renderDMSGServersLive)
			if err != nil {
				cmdutil.Exit(1)
			}
			err = livetui.Run(refresh, livetui.Options{
				Title:    "skywire cli visor dmsg-servers",
				Interval: time.Second,
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			return
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		servers, err := rpcClient.DMSGServers()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}

		if len(servers) == 0 {
			internal.PrintOutput(cmd.Flags(), []visorapi.DMSGServerInfo{}, "No DMSG servers connected\n")
			return
		}

		internal.PrintOutput(cmd.Flags(), servers, formatDMSGServers(servers))
	},
}

func formatDMSGServers(servers []visorapi.DMSGServerInfo) string {
	msg := "+--------------------------------------------------------------------+-------------+---------+\n"
	msg += fmt.Sprintf("| %-66s | %11s | %7s |\n", "Server Public Key", "Latency", "Streams")
	msg += "|--------------------------------------------------------------------+-------------+---------|\n"
	for _, server := range servers {
		latStr := "-"
		if server.Latency > 0 {
			latStr = fmt.Sprintf("%.1fms", float64(server.Latency.Milliseconds()))
		}
		strStr := strconv.Itoa(server.Streams)
		if server.Streams < 0 {
			strStr = "?"
		}
		msg += fmt.Sprintf("| %-66s | %11s | %7s |\n", server.PK.String(), latStr, strStr)
	}
	msg += "+--------------------------------------------------------------------+-------------+---------+\n"
	msg += "Note: Latency is measured via self-ping through each server.\n"
	msg += "Servers with '-' latency have not been measured yet (wait ~5s after startup).\n"
	msg += "Streams is the session's open mux stream count: 0 = idle (reapable once\n"
	msg += "over dmsg.sessions_count), '?' = unmeasurable (quic), treated as busy.\n"
	return msg
}

func renderDMSGServersLive(rpcClient visorapi.API) (string, error) {
	servers, err := rpcClient.DMSGServers()
	if err != nil {
		return "", err
	}
	if len(servers) == 0 {
		return "No DMSG servers connected\n", nil
	}
	return formatDMSGServers(servers), nil
}

var (
	logFollow       bool
	logMinLevel     string
	logModuleRegex  string
	logPollInterval time.Duration
)

func init() {
	runtimeLogsCmd.Flags().BoolVarP(&logFollow, "follow", "f", false,
		"stream new log entries as they arrive (cancel with ctrl+c)")
	runtimeLogsCmd.Flags().StringVarP(&logMinLevel, "min-level", "l", "",
		"minimum severity (trace|debug|info|warn|error|fatal|panic); empty = no filter")
	runtimeLogsCmd.Flags().StringVarP(&logModuleRegex, "module", "m", "",
		"regex filter on log _module field (empty = no filter)")
	runtimeLogsCmd.Flags().DurationVar(&logPollInterval, "interval", 500*time.Millisecond,
		"poll interval in --follow mode")
}

var runtimeLogsCmd = &cobra.Command{
	Use:   "log",
	Short: "Visor runtime logs",
	Long: `Returns runtime logs from the visor.

Without --follow: one-shot dump of the in-memory log buffer (same JSON
array shape as before).

With --follow: streams new entries as they arrive, polling
RuntimeLogsSince every --interval. The cursor advances on each tick;
if the buffer wraps past the cursor (Dropped > 0), a "[N entries
dropped]" marker is printed once.

Filters --min-level and --module apply in both modes. --json keeps
the raw per-entry JSON; otherwise entries are pretty-printed as
'  <time>  <LEVEL>  [<module>]  <msg>'.`,
	Run: func(cmd *cobra.Command, _ []string) {
		filter, ferr := newLogFilter(logMinLevel, logModuleRegex)
		if ferr != nil {
			internal.PrintFatalError(cmd.Flags(), ferr)
		}
		jsonOut, _ := cmd.Flags().GetBool("json") //nolint:errcheck

		if !logFollow {
			rpcClient, err := clirpc.Client(cmd.Flags())
			if err != nil {
				cmdutil.Exit(1)
			}
			logs, err := rpcClient.RuntimeLogs()
			if err != nil {
				internal.PrintFatalRPCError(cmd.Flags(), err)
			}
			renderLogs(logs, filter, jsonOut)
			return
		}

		// Follow: poll RuntimeLogsSince on a ticker. Bootstrap from
		if logPollInterval <= 0 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--interval must be above 0, not %s", logPollInterval))
		}
		session, err := clirpc.VisorSessionOpen(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		logsSince := func(cursor int64) (delta visorapi.RuntimeLogsDelta, err error) {
			err = session.Call(func(visor visorapi.API) error {
				delta, err = visor.RuntimeLogsSince(cursor)
				return err
			})
			return delta, err
		}
		// the current tail (since=0 → full buffer) so the operator
		// sees recent context, then advance the cursor. Cancel on
		// SIGINT/SIGTERM for a clean exit.
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		var cursor int64
		// Initial dump
		if first, ferr := logsSince(0); ferr == nil {
			cursor = first.Latest
			for _, entry := range first.Entries {
				printLogEntry(entry, filter, jsonOut)
			}
		}
		ticker := time.NewTicker(logPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			delta, err := logsSince(cursor)
			if err != nil {
				cmdutil.Eprintf("RuntimeLogsSince err: %v; trying again\n", err)
				continue
			}
			if delta.Latest < cursor {
				// The entry counter went backwards → the visor restarted.
				// Re-bootstrap from the fresh buffer instead of waiting
				// forever for a line number that will never come again.
				cursor = 0
				continue
			}
			cursor = delta.Latest
			if delta.Dropped > 0 {
				cmdutil.Eprintf("[%d entries dropped]\n", delta.Dropped)
			}
			for _, entry := range delta.Entries {
				printLogEntry(entry, filter, jsonOut)
			}
		}
	},
}

// logFilter encapsulates the --min-level and --module filters.
type logFilter struct {
	minSeverity int
	moduleRe    *regexp.Regexp
}

// severityRank returns a comparable rank for the log levels skywire
// emits. Unknown levels rank above panic so they're never filtered out
// by --min-level.
func severityRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "trace":
		return 10
	case "debug":
		return 20
	case "info":
		return 30
	case "warn", "warning":
		return 40
	case "error":
		return 50
	case "fatal":
		return 60
	case "panic":
		return 70
	}
	return 99
}

func newLogFilter(minLevel, modulePattern string) (*logFilter, error) {
	f := &logFilter{}
	if minLevel != "" {
		f.minSeverity = severityRank(minLevel)
		if f.minSeverity == 99 {
			return nil, fmt.Errorf("unknown --min-level %q (expected trace/debug/info/warn/error/fatal/panic)", minLevel)
		}
	}
	if modulePattern != "" {
		re, err := regexp.Compile(modulePattern)
		if err != nil {
			return nil, fmt.Errorf("invalid --module regex: %w", err)
		}
		f.moduleRe = re
	}
	return f, nil
}

func (f *logFilter) admit(entry map[string]any) bool {
	if f.minSeverity > 0 {
		level, _ := entry["level"].(string)
		if severityRank(level) < f.minSeverity {
			return false
		}
	}
	if f.moduleRe != nil {
		mod, _ := entry["_module"].(string)
		if !f.moduleRe.MatchString(mod) {
			return false
		}
	}
	return true
}

// renderLogs pretty-prints (or JSON-dumps) the buffer returned by
// RuntimeLogs(). Entries that fail to parse fall through as-is.
func renderLogs(raw string, filter *logFilter, jsonOut bool) {
	var entries []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		// Not JSON — print raw.
		cmdutil.Print(raw)
		return
	}
	for _, e := range entries {
		printLogEntry(string(e), filter, jsonOut)
	}
}

// printLogEntry parses one entry's JSON, applies the filter, and emits.
func printLogEntry(rawJSON string, filter *logFilter, jsonOut bool) {
	rawJSON = strings.TrimSpace(rawJSON)
	if rawJSON == "" {
		return
	}
	var entry map[string]any
	dec := json.NewDecoder(strings.NewReader(rawJSON))
	dec.UseNumber() // a float64 prints a byte count as 5.24288e+06
	if err := dec.Decode(&entry); err != nil {
		// Malformed — print raw so nothing is silently swallowed.
		cmdutil.Println(rawJSON)
		return
	}
	if !filter.admit(entry) {
		return
	}
	if jsonOut {
		cmdutil.Println(rawJSON)
		return
	}
	tStr, _ := entry["time"].(string)
	level, _ := entry["level"].(string)
	module, _ := entry["_module"].(string)
	msg, _ := entry["msg"].(string)
	// Trim extra fields onto the tail. Skip the four we already
	// rendered so they aren't duplicated.
	var extras []string
	for k, v := range entry {
		switch k {
		case "time", "level", "_module", "msg", "log_line":
			continue
		}
		extras = append(extras, fmt.Sprintf("%s=%v", k, v))
	}
	slices.Sort(extras)
	if len(extras) > 0 {
		cmdutil.Printf("  %s  %-5s  [%s]  %s  %s\n",
			tStr, strings.ToUpper(level), module, msg, strings.Join(extras, " "))
	} else {
		cmdutil.Printf("  %s  %-5s  [%s]  %s\n",
			tStr, strings.ToUpper(level), module, msg)
	}
}

var runtimeStatsCmd = &cobra.Command{
	Use:   "go",
	Short: "Go runtime statistics",
	Long:  "Returns Go runtime statistics including goroutine count and memory usage",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		stats, err := rpcClient.RuntimeStats()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}

		msg := ".:: Go Runtime Stats ::.\n"
		msg += fmt.Sprintf("Goroutines:  %d\n", stats.NumGoroutine)
		msg += fmt.Sprintf("CPUs:        %d\n", stats.NumCPU)
		msg += fmt.Sprintf("GOMAXPROCS:  %d\n", stats.GOMAXPROCS)
		msg += fmt.Sprintf("Go Version:  %s\n", stats.GoVersion)
		msg += "\n.:: Memory Stats ::.\n"
		msg += fmt.Sprintf("Alloc:       %.2f MB\n", float64(stats.MemAlloc)/1024/1024)
		msg += fmt.Sprintf("TotalAlloc:  %.2f MB\n", float64(stats.MemTotalAlloc)/1024/1024)
		msg += fmt.Sprintf("Sys:         %.2f MB\n", float64(stats.MemSys)/1024/1024)
		msg += fmt.Sprintf("HeapAlloc:   %.2f MB\n", float64(stats.MemHeapAlloc)/1024/1024)
		msg += fmt.Sprintf("HeapSys:     %.2f MB\n", float64(stats.MemHeapSys)/1024/1024)
		msg += fmt.Sprintf("NumGC:       %d\n", stats.NumGC)

		internal.PrintOutput(cmd.Flags(), stats, msg)
	},
}

// localUptime24h fetches the visor's local tier bitmaps and folds
// the trailing 24 wall-clock hours into one row of 24 hourly density
// blocks per tier. Returns (bars, pcts, true) on success or (nil,
// nil, false) when the stats store isn't available — same shape and
// shading as `cli ut tpd graph` so an operator can eyeball the local
// view next to TPD's network-wide one without doing mental conversion.
func localUptime24h(rpc visorapi.API) (map[string]string, map[string]float64, bool) {
	until := time.Now().UTC()
	since := until.Add(-24 * time.Hour)
	resp, err := rpc.LocalUptimeStats(visorapi.LocalUptimeArgs{Since: since, Until: until})
	if err != nil || resp == nil || len(resp.Tiers) == 0 {
		return nil, nil, false
	}

	const slotsPerHour = 12 // 5-minute slots
	const totalHours = 24
	bars := make(map[string]string, len(resp.Tiers))
	pcts := make(map[string]float64, len(resp.Tiers))

	// Build a flat slice of 288 slot characters covering the rolling
	// window: yesterday's slots from `now`-onwards onward through
	// today's slots up to `now`. Crossing the UTC midnight boundary
	// is the only fiddly part — same composition logic the CLI's
	// rolling-window mode uses, just inlined since pkg-level helpers
	// aren't exported.
	for tier, days := range resp.Tiers {
		// Pull yesterday + today (if present) — those are the only
		// dates a 24h window can touch.
		todayKey := until.UTC().Format("2006-01-02")
		yesterdayKey := until.UTC().Add(-24 * time.Hour).Format("2006-01-02")
		todayAscii := days[todayKey]
		yestAscii := days[yesterdayKey]

		nowSlot := until.UTC().Hour()*slotsPerHour + until.UTC().Minute()/5
		// Window starts (24h*12 = 288) slots before nowSlot. Negative
		// indices wrap into yesterday's slot space.
		var slots [288]byte
		for i := range 288 {
			abs := nowSlot - 288 + i
			var src string
			if abs < 0 {
				src = yestAscii
				abs += 288 // map -1 → yesterday's slot 287, etc.
			} else {
				src = todayAscii
			}
			if abs >= 0 && abs < len(src) && src[abs] == '.' {
				slots[i] = '.'
			} else {
				slots[i] = ' '
			}
		}

		// Roll up into 24 hourly density blocks.
		var b strings.Builder
		var onlineSlots int
		var totalSlotsKnown int
		for h := range totalHours {
			count := 0
			for s := range slotsPerHour {
				idx := h*slotsPerHour + s
				if slots[idx] == '.' {
					count++
				}
			}
			onlineSlots += count
			totalSlotsKnown += slotsPerHour
			b.WriteString(shadeForCount(count))
		}
		bars[tier] = b.String()
		if totalSlotsKnown > 0 {
			pcts[tier] = 100 * float64(onlineSlots) / float64(totalSlotsKnown)
		}
	}
	return bars, pcts, true
}

// shadeForCount maps an online-slot count (0–12) per hour to one of five
// density characters. Delegates to uptimestats.ShadeForCount so the
// visor-info bar reads identically next to `cli ut tpd graph` output —
// this used to be a verbatim copy, which is the drift the hoist removed.
func shadeForCount(count int) string { return uptimestats.ShadeForCount(count) }

// formatARAddr renders one AR self-registration entry.
//
// SUDPH and STCPR populate the two address fields differently:
//   - STCPR: RemoteAddr is just the IP, Port is the listen port —
//     join them with ':' to get a dialable host:port.
//   - SUDPH: RemoteAddr is the NAT-mapped public ip:port observed
//     by STUN, Port is the local listen port. They typically agree
//     when the NAT preserves the port; they diverge under symmetric
//     or port-rewriting NAT and that divergence is worth seeing.
//
// The previous formatter just appended ":port" unconditionally and
// produced "ip:port:port" for SUDPH whenever RemoteAddr already
// carried a port.
// buildSummaryMessage is the livetui Refresh callback wrapper: returns
// only the human-readable text. The one-shot Run path uses the richer
// buildSummaryMessageWithData below so it can also emit JSON.
func buildSummaryMessage(rpcClient visorapi.API) (string, error) {
	msg, _, _, err := buildSummaryMessageWithData(rpcClient)
	return msg, err
}

// buildSummaryMessageWithData fetches the visor's summary + AR
// registration and returns the rendered human-readable string plus
// the raw structs so the caller can build a JSON payload. Extracted
// from summaryCmd.Run so it can be re-invoked on every livetui tick.
func buildSummaryMessageWithData(rpcClient visorapi.API) (string, *visorapi.Summary, *visorapi.ARSelfRegistration, error) {
	summary, err := rpcClient.Summary()
	if err != nil {
		return "", nil, nil, err
	}

	// Build list of connected DMSG servers with latencies
	dmsgServersStr := ""
	for i, server := range summary.DMSGServers {
		if i > 0 {
			dmsgServersStr += "\n              "
		}
		latStr := ""
		if server.Latency > 0 {
			latStr = fmt.Sprintf(" (%.1fms)", float64(server.Latency.Milliseconds()))
		}
		dmsgServersStr += server.PK.String() + latStr
	}
	if dmsgServersStr == "" {
		dmsgServersStr = "(none)"
	}

	// Build geo location string
	geoStr := ""
	if summary.Overview.CityName != "" || summary.Overview.RegionName != "" || summary.Overview.CountryCode != "" {
		parts := []string{}
		if summary.Overview.CityName != "" {
			parts = append(parts, summary.Overview.CityName)
		}
		if summary.Overview.RegionName != "" {
			parts = append(parts, summary.Overview.RegionName)
		}
		if summary.Overview.CountryCode != "" {
			parts = append(parts, summary.Overview.CountryCode)
		}
		geoStr = strings.Join(parts, ", ")
	}

	msg := fmt.Sprintf(".:: Visor Summary ::.\nPublic key: %q\n", summary.Overview.PubKey)
	if summary.Overview.Hostname != "" {
		msg += fmt.Sprintf("Hostname: %s\n", summary.Overview.Hostname)
	}
	msg += fmt.Sprintf("Symmetric NAT: %t\nLocal IP: %s\nPublic IP: %s\n",
		summary.Overview.SymmetricNAT, summary.Overview.LocalIP, summary.Overview.PublicIP)

	if geoStr != "" {
		msg += fmt.Sprintf("Location: %s\n", geoStr)
	}

	msg += fmt.Sprintf("DMSG Servers (%d connected):\n              %s\n", len(summary.DMSGServers), dmsgServersStr)
	if len(summary.DmsgRelays) > 0 {
		msg += fmt.Sprintf("DMSG relay sessions: %d\n", len(summary.DmsgRelays))
	}
	// Only when it was actually measured. The tracker keys on the visor's own
	// PK and usually holds no entry for it, leaving the zero value — which
	// printed as a confident "DMSG Latency: 0s" directly under a list of
	// servers whose real round-trips were hundreds of milliseconds. Say
	// nothing rather than something false; the per-server figures above are
	// the measured ones.
	if summary.DmsgStats != nil && summary.DmsgStats.RoundTrip > 0 {
		msg += fmt.Sprintf("DMSG Latency: %s\n", summary.DmsgStats.RoundTrip)
	}

	// Transport summary by type, and by how many DISTINCT peers those
	// transports reach. The totals alone cannot tell ten links to ten visors
	// from ten links to three, which is the question being asked of this line
	// most of the time.
	tpCounts := make(map[string]int)
	peers := make(map[cipher.PubKey]struct{})
	for _, tp := range summary.Overview.Transports {
		tpCounts[string(tp.Type)]++
		peers[tp.Remote] = struct{}{}
	}
	tpTotal := len(summary.Overview.Transports)
	tpStr := fmt.Sprintf("%d", tpTotal)
	if tpTotal > 0 {
		// Sorted: ranging a map rendered these in a different order run to
		// run, which makes two otherwise identical summaries look different.
		types := make([]string, 0, len(tpCounts))
		for tpType := range tpCounts {
			types = append(types, tpType)
		}
		slices.Sort(types)
		parts := make([]string, 0, len(types))
		for _, tpType := range types {
			parts = append(parts, fmt.Sprintf("%s: %d", strings.ToUpper(tpType), tpCounts[tpType]))
		}
		tpStr += " (" + strings.Join(parts, ", ") + ")"
		tpStr += fmt.Sprintf(" to %s", pluralVisors(len(peers)))
	}
	msg += fmt.Sprintf("Transports: %s\n", tpStr)

	// AR registration: best-effort. A failure here means we'll skip the
	// AR section in human output and emit nothing for it in JSON; the
	// rest of the summary is still useful.
	var arSelf *visorapi.ARSelfRegistration
	if reg, regErr := rpcClient.ARSelfInfo(); regErr == nil {
		arSelf = reg
		msg += renderARSection(reg)
	}

	// Hypervisor section: (a) whether this visor serves the
	// hypervisor UI and at what bind address, (b) configured remote
	// hypervisors from the static config, (c) the runtime-connected
	// subset. Renders all three so the operator can see both the
	// declared intent and the live state in one place.
	if summary.Hypervisor {
		if summary.HypervisorAddr != "" {
			msg += fmt.Sprintf("Hypervisor UI: enabled at %s\n", summary.HypervisorAddr)
		} else {
			msg += "Hypervisor UI: enabled\n"
		}
	} else {
		msg += "Hypervisor UI: disabled\n"
	}
	if len(summary.Overview.Hypervisors) > 0 {
		msg += fmt.Sprintf("Remote Hypervisors (configured, %d):\n", len(summary.Overview.Hypervisors))
		for _, pk := range summary.Overview.Hypervisors {
			msg += "  " + pk.String() + "\n"
		}
	}
	if len(summary.Overview.ConnectedHypervisor) > 0 {
		msg += fmt.Sprintf("Remote Hypervisors (connected, %d):\n", len(summary.Overview.ConnectedHypervisor))
		for _, pk := range summary.Overview.ConnectedHypervisor {
			msg += "  " + pk.String() + "\n"
		}
	}

	msg += fmt.Sprintf("Visor Version: %s\nConfig Version: %s\nUptime Tracker: %s\nTime Online: %f seconds\nBuild Tag: %s\n",
		summary.Overview.BuildInfo.Version, summary.ConfigVersion, summary.Health.ServicesHealth, summary.Uptime, summary.BuildTag)

	// Last-24h rolling uptime per local-tier bitmap. Same source as
	// the hvui's per-visor Uptime tab and `/stats/uptime` on the
	// logserver — all read pkg/visor/stats — so the bar here is
	// what the integrated tracker recorded for THIS visor, not the
	// network-wide TPD aggregate. Best-effort: if the store isn't
	// initialized (rare; e.g. partial startup) we skip the section.
	if uptimeBars, uptimePcts, ok := localUptime24h(rpcClient); ok && len(uptimeBars) > 0 {
		msg += "Local uptime (last 24h, hour blocks):\n"
		for _, name := range []string{"process", "dmsg", "skynet"} {
			bar, found := uptimeBars[name]
			if !found {
				continue
			}
			pct := uptimePcts[name]
			msg += fmt.Sprintf("  %-7s  %s  %5.1f%%\n", name, bar, pct)
		}
	}

	return msg, summary, arSelf, nil
}

// dmsgLatency renders the visor's dmsg round-trip, or empty when there is no
// measurement. The tracker keys on the visor's own public key and usually has
// no entry for it, so the summary carries a zero value that is not a latency of
// zero — it is the absence of one. Reporting it as "0s" beside per-server
// round-trips in the hundreds of milliseconds is worse than reporting nothing.
//
// Nil-safe because it must be: the hypervisor path deliberately leaves this nil
// when stats are missing, and this call site used to dereference it blind.
func dmsgLatency(summary *visorapi.Summary) string {
	if summary.DmsgStats == nil || summary.DmsgStats.RoundTrip <= 0 {
		return ""
	}
	return summary.DmsgStats.RoundTrip.String()
}

// renderARSection renders the visor's own AR registration.
//
// Split out from the summary so the distinction it exists to draw can be
// tested: a transport type the visor CHECKED and is not registered for is
// reported as such, while a type it never mentioned produces no line at all.
// Only the visor knows which of those it means, and an older one — reached
// over --via or --rpc, since locally the CLI and the visor are one binary —
// reports no Queried list, so its silence must stay silent here.
func renderARSection(reg *visorapi.ARSelfRegistration) string {
	if reg == nil || len(reg.Entries) == 0 {
		return "AR Registration: (none)\n"
	}
	msg := "AR Registration:\n"
	have := make(map[string]bool, len(reg.Entries))
	for _, e := range reg.Entries {
		have[e.Type] = true
		addr := formatARAddr(e)
		// The WT certificate hash is what a browser has to pin to dial this
		// visor, so it belongs beside the endpoint it applies to. Abbreviated:
		// it is 64 hex characters, and --json carries the full value.
		if e.CertHash != "" {
			addr += fmt.Sprintf(" (cert %s)", abbrevHash(e.CertHash))
		}
		msg += fmt.Sprintf("  %-6s %s\n", strings.ToUpper(e.Type), addr)
	}
	for _, tpType := range reg.Queried {
		if !have[tpType] {
			msg += fmt.Sprintf("  %-6s (not registered)\n", strings.ToUpper(tpType))
		}
	}
	return msg
}

// abbrevHash shortens a hex digest for a summary line, keeping enough of both
// ends to compare against another rendering of the same hash by eye.
func abbrevHash(h string) string {
	const keep = 8
	if len(h) <= 2*keep+1 {
		return h
	}
	return h[:keep] + "…" + h[len(h)-keep:]
}

// pluralVisors renders a distinct-peer count with its noun agreed.
func pluralVisors(n int) string {
	if n == 1 {
		return "1 visor"
	}
	return fmt.Sprintf("%d visors", n)
}

func formatARAddr(e visorapi.ARSelfEntry) string {
	v4 := formatARAddrV4(e)
	if e.RemoteAddrV6 == "" {
		return v4
	}
	// Dual-stack — surface both addresses with explicit family
	// labels. The v6 side is rendered verbatim from RemoteAddrV6
	// (already host:port from splitFamilyAddr in #2715) so the
	// bracketed form is preserved.
	return fmt.Sprintf("%s [v4] / %s [v6]", v4, e.RemoteAddrV6)
}

// formatARAddrV4 renders just the IPv4 portion. Split out from
// formatARAddr so dual-stack rendering can reuse the existing logic
// without duplicating it. Pre-#1525 callers see no behavior change
// (formatARAddr falls through to this when no v6 is set).
func formatARAddrV4(e visorapi.ARSelfEntry) string {
	if e.RemoteAddr == "" && e.Port == "" {
		return "(unknown)"
	}
	if e.RemoteAddr == "" {
		return e.Port
	}
	host, mapped, splitErr := net.SplitHostPort(e.RemoteAddr)
	if splitErr != nil {
		// RemoteAddr has no port; fall back to the legacy join.
		if e.Port != "" {
			return e.RemoteAddr + ":" + e.Port
		}
		return e.RemoteAddr
	}
	if e.Port == "" || e.Port == mapped {
		return e.RemoteAddr
	}
	// NAT-mapped port differs from the visor's listen port — surface both.
	return fmt.Sprintf("%s (listen :%s)", net.JoinHostPort(host, mapped), e.Port)
}
