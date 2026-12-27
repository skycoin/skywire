// Package clivisor cmd/skywire-cli/commands/visor/process.go c4-vis-cli
package clivisor

import (
	"context"
	"errors"
	"fmt"
	"os/user"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
)

var sourcerun bool
var root bool

func init() {
	// Only the root check; see cmd/skywire-cli/commands/config/update.go —
	// a host with no resolvable user is not root, not a reason to panic.
	if usrLvl, err := user.Current(); err == nil && usrLvl.Username == "root" {
		root = true
	}
	RootCmd.AddCommand(startCmd)
	RootCmd.AddCommand(reloadCmd)
	RootCmd.AddCommand(suspendCmd)
	RootCmd.AddCommand(resumeCmd)
	RootCmd.AddCommand(isSuspendedCmd)
	RootCmd.AddCommand(shutdownCmd)
	startCmd.Flags().BoolVarP(&sourcerun, "src", "s", false, "'go run' external commands from the skywire sources")
}

// TODO(ersonp): get help from moses for it's usage
var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start visor",
	Run: func(cmd *cobra.Command, _ []string) {
		var output string
		var err error
		if !sourcerun {
			if root {
				//if skywire is installed as a command from a package, we can use the -p flag here
				output, err = script.Exec(`skywire-visor -p`).String()
			} else {
				//if the config exists in the userspace and this command was not run as root
				output, err = script.Exec(`skywire-visor -u`).String()
			}
		} else {
			output, err = script.Exec(`bash -c 'go run cmd/skywire-visor/skywire-visor.go'`).String()
		}
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Failed to start visor: %v", err))
		}
		internal.PrintOutput(cmd.Flags(), output, fmt.Sprintln(output))
	},
}

var reloadCmd = &cobra.Command{
	Use:    "reload",
	Short:  "reload visor",
	Hidden: true,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}

		// The visor answers before it reloads, but the reload may win the race.
		if err := rpcClient.Reload(); clirpc.Refused(err) || errors.Is(err, context.DeadlineExceeded) {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error reloading visor: %w", err))
		}
		internal.PrintOutput(cmd.Flags(), "Visor reloaded", fmt.Sprintln("Visor reloaded"))
	},
}

var suspendCmd = &cobra.Command{
	Use:   "suspend",
	Short: "Suspend visor (tear down networking, keep local RPC)",
	Long: `Make the visor quiescent without stopping the process.

Tears down all network subsystems — transports, routing, apps, dmsg,
autoconnect, address-resolver/TPD registration and the reward heartbeat —
keeping only the local RPC listener alive. The node stops earning, routing
and serving apps and drops off dmsg discovery, but stays controllable on
its local RPC so it can be resumed. Privilege-free alternative to stopping
the service manager unit. Resume with 'skywire cli visor resume'.`,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		if err := rpcClient.Suspend(); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error suspending visor: %v", err))
		}
		internal.PrintOutput(cmd.Flags(), "Visor suspended", fmt.Sprintln("Visor suspended"))
	},
}

var resumeCmd = &cobra.Command{
	Use:   "resume",
	Short: "Resume a suspended visor",
	Long: `Bring a suspended visor fully back online by re-running its module graph.

Resume re-inits every network subsystem, which takes several seconds and
severs the in-flight RPC connection mid-re-init (the same way 'reload'
does — the local RPC LISTENER stays up, only this one call's connection
drops). So it's fired in the background and the result is confirmed by
polling the suspend state on fresh connections rather than waiting on the
severed call.`,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		// Fire Resume; its own connection is expected to EOF during the
		// re-init, so don't treat that as fatal — the state is polled below.
		go func() { _ = rpcClient.Resume() }() //nolint:errcheck

		// Poll Suspended on fresh connections until it clears (resume
		// finished flipping state) or we give up waiting.
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			<-time.After(2 * time.Second)
			rc, e := clirpc.Client(cmd.Flags())
			if e != nil {
				continue
			}
			suspended, e := rc.Suspended()
			if e == nil && !suspended {
				internal.PrintOutput(cmd.Flags(), "Visor resumed", fmt.Sprintln("Visor resumed"))
				return
			}
		}
		internal.PrintOutput(cmd.Flags(), "Visor resume initiated",
			fmt.Sprintln("Visor resume initiated (still re-initializing; check 'visor suspended')"))
	},
}

var isSuspendedCmd = &cobra.Command{
	Use:   "suspended",
	Short: "Report whether the visor is suspended",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		suspended, err := rpcClient.Suspended()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("error querying suspend state: %v", err))
		}
		internal.PrintOutput(cmd.Flags(), suspended, fmt.Sprintln(suspended))
	},
}

var shutdownCmd = &cobra.Command{
	Use:   "halt",
	Short: "Stop a running visor",
	Long:  "Stop a running visor",
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		// The visor exits in the call, so a lost connection is the normal end.
		err = rpcClient.Shutdown()
		if clirpc.Refused(err) {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("the visor did not shut down: %w", err))
		}
		result := "Visor was shut down"
		if errors.Is(err, context.DeadlineExceeded) {
			result = "Visor is still shutting down"
		}
		internal.PrintOutput(cmd.Flags(), result, fmt.Sprintln(result))
	},
}
