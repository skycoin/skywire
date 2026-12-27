// Package commands cmd/dmsg/pty-cli/commands/root.go c3-net-dmsg
package commands

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/0magnet/calvin"
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cmdutil"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	dmsgcli "github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/pty"
)

var cli = pty.DefaultCLI()

// path for config file ( required for whitelists )
var (
	defaultConfPath = "config.json"
	confPath        string
	// conf to update whitelists
	conf       pty.Config
	remoteAddr dmsg.Addr
	cmdName    = pty.DefaultCmd
	cmdArgs    []string

	execTimeout string
	execEnv     []string
)

func init() {
	RootCmd.Flags().StringVarP(&cli.Net, "clinet", "n", cli.Net, "network to use for dialing to dmsgpty-host")
	RootCmd.Flags().StringVarP(&cli.Addr, "cliaddr", "r", cli.Addr, "address to use for dialing to dmsgpty-host")
	RootCmd.Flags().StringVarP(&confPath, "confpath", "p", defaultConfPath, "config path")
	RootCmd.Flags().Var(&remoteAddr, "addr", "remote dmsg address of format 'pk:port'\n If unspecified, the pty will start locally\n")
	RootCmd.Flags().StringVarP(&cmdName, "cmd", "c", cmdName, "name of command to run\n")
	RootCmd.Flags().StringSliceVarP(&cmdArgs, "args", "a", cmdArgs, "command arguments")

	RootCmd.AddCommand(execCmd)
	execCmd.Flags().StringVarP(&cli.Net, "clinet", "n", cli.Net, "network to use for dialing to dmsgpty-host")
	execCmd.Flags().StringVarP(&cli.Addr, "cliaddr", "r", cli.Addr, "address to use for dialing to dmsgpty-host")
	execCmd.Flags().StringVarP(&confPath, "confpath", "p", defaultConfPath, "config path")
	execCmd.Flags().Var(&remoteAddr, "addr", "remote dmsg address of format 'pk:port'; required for remote exec")
	execCmd.Flags().StringVarP(&execTimeout, "timeout", "t", "30s", "max command duration (e.g. 30s, 2m); host-side cap is 5m")
	execCmd.Flags().StringArrayVarP(&execEnv, "env", "e", nil, "extra env var KEY=VALUE; repeatable")
}

// RootCmd contains commands for dmsgpty-cli; which interacts with the dmsgpty-host instance (i.e. skywire-visor)
var RootCmd = &cobra.Command{
	Use:   dmsgcli.ExecName(),
	Short: "DMSG pseudoterminal command line interface",
	Long: calvin.AsciiFont("dmsgpty-cli") + `
	DMSG pseudoterminal command line interface`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	PreRun: func(*cobra.Command, []string) {
		if _, err := os.Stat(confPath); err != nil {
			cli.Log.Fatalf("Config file %s not found.", confPath)
		}

		// read file using ioutil
		file, err := os.ReadFile(confPath) //nolint:gosec
		if err != nil {
			cli.Log.Fatalln("Unable to read ", confPath, err)
		}

		// store config.json into conf to manipulate whitelists
		err = json.Unmarshal(file, &conf)
		if err != nil {
			cli.Log.Fatalf("%s is not a valid config: %v", confPath, err)
		}
		conf.CLIAddr = pty.ParseWindowsEnv(conf.CLIAddr)
		if conf.CLIAddr != "" {
			cli.Addr = conf.CLIAddr
		}
		if conf.CLINet != "" {
			cli.Net = conf.CLINet
		}
		if remoteAddr.Port == 0 {
			remoteAddr.Port = pty.DefaultPort
		}
	},
	RunE: func(_ *cobra.Command, _ []string) error {
		if _, err := buildinfo.Get().WriteTo(log.Writer()); err != nil {
			log.Printf("Failed to output build info: %v", err)
		}

		ctx, cancel := cmdutil.SignalContext(context.Background(), nil)
		defer cancel()

		if remoteAddr.PK.Null() {
			// Local pty.
			return cli.StartLocalPty(ctx, cmdName, cmdArgs...)
		}
		// Remote pty.
		return cli.StartRemotePty(ctx, remoteAddr.PK, remoteAddr.Port, cmdName, cmdArgs...)
	},
}

// execCmd is the non-interactive variant: runs a single command on
// the remote (or local) dmsgpty host and prints its captured
// stdout/stderr + exits with the remote's exit code.
//
// Same trust model as RootCmd (interactive shell): the dmsgpty
// whitelist gates dial-in. Hosts that trust a PK to spawn a shell
// implicitly trust it to run one command — strictly less powerful
// surface.
var execCmd = &cobra.Command{
	Use:                   "exec <command> [args...]",
	Short:                 "Run a one-shot command on a remote dmsgpty host (no TTY)",
	Args:                  cobra.MinimumNArgs(1),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	PreRun:                RootCmd.PreRun,
	RunE: func(cmd *cobra.Command, args []string) error {
		timeout, err := time.ParseDuration(execTimeout)
		if err != nil {
			return err
		}
		name := args[0]
		var argv []string
		if len(args) > 1 {
			argv = args[1:]
		}
		ctx, cancel := cmdutil.SignalContext(context.Background(), nil)
		defer cancel()

		var resp *pty.CommandExecResult
		if remoteAddr.PK.Null() {
			resp, err = cli.ExecLocal(ctx, name, argv, execEnv, nil, timeout)
		} else {
			resp, err = cli.ExecRemote(ctx, remoteAddr.PK, remoteAddr.Port, name, argv, execEnv, nil, timeout)
		}
		if err != nil {
			return err
		}
		if len(resp.Stdout) > 0 {
			_, _ = cmdutil.Stdout().Write(resp.Stdout) //nolint:errcheck
		}
		if len(resp.Stderr) > 0 {
			_, _ = cmdutil.Stderr().Write(resp.Stderr) //nolint:errcheck
		}
		if resp.StdoutTruncated {
			cmdutil.Eprintf("[stdout truncated at 16MiB]\n") //nolint:errcheck
		}
		if resp.StderrTruncated {
			cmdutil.Eprintf("[stderr truncated at 16MiB]\n") //nolint:errcheck
		}
		if resp.TimedOut {
			cmdutil.Eprintf("[timed out after %dms]\n", resp.DurationMS) //nolint:errcheck
			cmdutil.Exit(124)
		}
		if resp.ExitCode != 0 {
			cmdutil.Exit(resp.ExitCode)
		}
		return nil
	},
}

// Execute executes the root command.
func Execute() {
	dmsgcli.Execute(RootCmd)
}
