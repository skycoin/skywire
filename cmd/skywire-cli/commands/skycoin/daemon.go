// Package cliskycoin cmd/skywire-cli/commands/skycoin/daemon.go c4-vis-cli
package cliskycoin

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// daemon-add flag bindings.
var (
	daemonAddFiberToml string
	daemonAddPort      int
	daemonAddDataDir   string
	daemonAddAPISets   string
	daemonAddAutoStart bool
	daemonAddStart     bool
)

// daemonArgs are the args of a daemon entry, as config gen writes them.
func daemonArgs(port int, dataDir, apiSets string) []string {
	args := []string{"skycoin", "daemon", "--web-interface-port", strconv.Itoa(port)}
	if dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	if apiSets != "" {
		return append(args, "--enable-api-sets", apiSets)
	}
	return append(args, "--enable-all-api-sets=true")
}

// daemonPortFree returns the first HTTP port from 6420 up that no daemon entry uses.
func daemonPortFree(apps []*appserver.AppState) int {
	const basePort, step = 6420, 2
	used := map[string]bool{}
	for _, a := range apps {
		if !isDaemon(a.Name) {
			continue
		}
		port := visorconfig.AppArgValue(a.Args, "web-interface-port")
		if port == "" {
			port = strconv.Itoa(basePort)
		}
		used[port] = true
	}
	port := basePort
	for used[strconv.Itoa(port)] {
		port += step
	}
	return port
}

var daemonListCmd = &cobra.Command{
	Use:   "list",
	Short: "List skycoin-daemon instances on the visor",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		states, err := rpcClient.Apps()
		internal.Catch(cmd.Flags(), err)

		// daemonEntry is the --json / --jq shape: one row per daemon
		// instance. Collected alongside the human table so scripted
		// consumers get structured data instead of the empty object the
		// prior `nil` argument produced.
		type daemonEntry struct {
			Name      string `json:"name"`
			AutoStart bool   `json:"auto_start"`
			Status    string `json:"status"`
			FiberToml string `json:"fiber_toml"`
		}
		entries := []daemonEntry{}

		var b bytes.Buffer
		w := tabwriter.NewWriter(&b, 0, 0, 5, ' ', tabwriter.TabIndent)
		_, _ = fmt.Fprintln(w, "name\tauto_start\tstatus\tfiber_toml") //nolint:errcheck
		for _, s := range states {
			if !isDaemon(s.Name) {
				continue
			}
			status := "stopped"
			switch s.Status {
			case appserver.AppStatusRunning:
				status = "running"
			case appserver.AppStatusErrored:
				status = "errored"
			case appserver.AppStatusStarting:
				status = "starting"
			}
			fiber := envValue(s.Env, "FIBER_TOML")
			if fiber == "" {
				fiber = "(skycoin defaults)"
			}
			entries = append(entries, daemonEntry{Name: s.Name, AutoStart: s.AutoStart, Status: status, FiberToml: fiber})
			_, _ = fmt.Fprintf(w, "%s\t%t\t%s\t%s\n", s.Name, s.AutoStart, status, fiber) //nolint:errcheck
		}
		_ = w.Flush() //nolint:errcheck
		internal.PrintOutput(cmd.Flags(), entries, b.String())
	},
}

var daemonAddCmd = &cobra.Command{
	Use:   "add <instance-name>",
	Short: "Add a new skycoin-daemon instance",
	Long: `Add a new skycoin-daemon instance to the running visor. The
instance is named "skycoin-daemon-<instance-name>" — pass any
identifier; e.g. 'add aix' creates 'skycoin-daemon-aix'.

The entry runs "skywire skycoin daemon". When it cannot be configured it is
removed again.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		instance := strings.TrimSpace(args[0])
		if instance == "" {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("instance name must not be empty"))
		}
		appName := skyenv.SkycoinDaemonName + "-" + instance

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}

		port := daemonAddPort
		if port == 0 {
			states, err := rpcClient.Apps()
			internal.Catch(cmd.Flags(), err)
			port = daemonPortFree(states)
		}
		if err := rpcClient.AddApp(appName, "skywire"); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("AddApp(%s): %w", appName, err))
		}
		err = rpcClient.SetAppArgs(appName, daemonArgs(port, daemonAddDataDir, daemonAddAPISets))
		if err == nil && daemonAddFiberToml != "" {
			err = rpcClient.SetAppEnv(appName, "FIBER_TOML", daemonAddFiberToml)
		}
		if err == nil && daemonAddAutoStart {
			err = rpcClient.SetAutoStart(appName, true)
		}
		if err != nil {
			if delErr := rpcClient.DeleteApp(appName); delErr != nil {
				err = errors.Join(err, fmt.Errorf("the entry %s stays in the config: %w", appName, delErr))
			}
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("configure %s: %w", appName, err))
		}

		if daemonAddStart {
			if err := rpcClient.StartApp(appName); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("StartApp: %w", err))
			}
		}

		cmdutil.Eprintf("Added %s on HTTP port %d", appName, port)
		if daemonAddFiberToml != "" {
			cmdutil.Eprintf(" (FIBER_TOML=%s)", daemonAddFiberToml)
		}
		cmdutil.Eprintln()
	},
}

var daemonStartCmd = &cobra.Command{
	Use:   "start <instance-name>",
	Short: "Start a skycoin-daemon instance",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		appName := skyenv.SkycoinDaemonName + "-" + args[0]
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		internal.Catch(cmd.Flags(), rpcClient.StartApp(appName))
		internal.PrintOutput(cmd.Flags(), nil, "OK\n")
	},
}

var daemonStopCmd = &cobra.Command{
	Use:   "stop <instance-name>",
	Short: "Stop a skycoin-daemon instance",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		appName := skyenv.SkycoinDaemonName + "-" + args[0]
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		internal.Catch(cmd.Flags(), rpcClient.StopApp(appName))
		internal.PrintOutput(cmd.Flags(), nil, "OK\n")
	},
}

// isDaemon reports whether an app name belongs to the skycoin-daemon
// family — either the canonical single-instance name or a
// multi-instance "skycoin-daemon-<...>" suffix.
func isDaemon(name string) bool {
	return name == skyenv.SkycoinDaemonName ||
		strings.HasPrefix(name, skyenv.SkycoinDaemonName+"-")
}

// envValue returns the value for KEY in a KEY=VALUE list, or "" if
// the key isn't present.
func envValue(env []string, key string) string {
	prefix := key + "="
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			return e[len(prefix):]
		}
	}
	return ""
}
