// Package commands cmd/apps/pty/commands/pty.go c3-vis-pty
//
// `skywire app pty <mode>` command tree with visor, dmsg, tcp and http modes. Each mode
// delegates to a cmd/dmsg/pty-{host,ui,cli} RootCmd, also mounted as `dmsg pty` (RFC #2775).
package commands

import (
	"fmt"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	dpc "github.com/skycoin/skywire/cmd/dmsg/pty-cli/commands"
	dph "github.com/skycoin/skywire/cmd/dmsg/pty-host/commands"
	dpu "github.com/skycoin/skywire/cmd/dmsg/pty-ui/commands"
)

// RootCmd is the `app pty` command. Mounted onto the top-level
// appsCmd by cmd/skywire/commands/root.go.
var RootCmd = &cobra.Command{
	Use:   "pty",
	Short: "Pseudoterminal (interactive shell) server and client",
	Long: `Pseudoterminal (pty) — interactive shell over a network.

The same pty subsystem runs in four modes:

  visor     Visor-hosted Internal app (managed by the launcher;
            invoke via 'cli visor app start pty' once Phase 3.3
            lands, not via this command).
  dmsg      Standalone server with a dmsg listener. Pair with
            --no-dmsg + --tcplisten for a tcp-only deployment.
  tcp       Standalone tcp-only listener (ssh equivalent). Same
            crypto as dmsg's noise layer, transported over raw
            TCP. Requires --addr.
  http      HTTP/WebSocket bridge serving a real pty in a browser.
            Connects to a running mode-1/2/3 pty server.

Auth model inherits the underlying transport's noise-XK + PK
whitelist. See 'skywire app pty <mode> --help' for per-mode flags.`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
}

func init() {
	RootCmd.AddCommand(
		newDelegateCmd(
			"dmsg",
			"Run a standalone pty server (dmsg listener; +TCP via --tcplisten)",
			dph.RootCmd,
		),
		newTCPCmd(dph.RootCmd),
		newDelegateCmd(
			"http",
			"Serve a pty over HTTP/WebSocket for browser-rendered terminal",
			dpu.RootCmd,
		),
		newDelegateCmd(
			"exec",
			"Dial a remote pty server and run a command (whitelist subcommands underneath)",
			dpc.RootCmd,
		),
	)
}

// newDelegateCmd wraps target and calls its Run/RunE, since SetArgs+Execute recurses until
// the stack overflows. --help is caught before ParseFlags so target's own help shows.
func newDelegateCmd(use, short string, target *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:                   use,
		Short:                 short,
		DisableFlagParsing:    true,
		SilenceErrors:         true,
		SilenceUsage:          true,
		DisableSuggestions:    true,
		DisableFlagsInUseLine: true,
		RunE: func(_ *cobra.Command, args []string) error {
			for _, a := range args {
				if a == "--" {
					break
				}
				if a == "--help" || a == "-h" {
					if sub, _, err := target.Find(args); err == nil {
						return sub.Help()
					}
					return target.Help()
				}
			}
			return delegateRun(target, args)
		},
	}
}

// delegateRun runs target, or the subcommand args name, with its PreRun. target.Execute
// would start again at the root command and never end.
func delegateRun(target *cobra.Command, args []string) error {
	if sub, rest, err := target.Find(args); err == nil && sub != target {
		target, args = sub, rest
	}
	if err := target.ParseFlags(args); err != nil {
		return err
	}
	remaining := target.Flags().Args()
	if err := target.ValidateArgs(remaining); err != nil {
		return err
	}
	switch {
	case target.PreRunE != nil:
		if err := target.PreRunE(target, remaining); err != nil {
			return err
		}
	case target.PreRun != nil:
		target.PreRun(target, remaining)
	}
	if target.RunE != nil {
		return target.RunE(target, remaining)
	}
	if target.Run != nil {
		target.Run(target, remaining)
	}
	return nil
}

// newTCPCmd builds the `tcp` mode wrapper. It parses its own flags to require --addr, then
// passes --no-dmsg and --tcplisten <addr> to the dmsg-host RootCmd.
func newTCPCmd(target *cobra.Command) *cobra.Command {
	var addr, conf string
	cmd := &cobra.Command{
		Use:   "tcp",
		Short: "Run a standalone pty server with a TCP listener only (ssh equivalent, --no-dmsg)",
		Long: `Run the pty server in tcp-standalone mode — no dmsg client,
no dmsg-discovery entry. TCP listener with mutual-PK Noise XK
handshake gates inbound connections. The same crypto as dmsg's
noise layer, transported over raw TCP.

Equivalent to:
  skywire app pty dmsg --no-dmsg --tcplisten <addr>

The secret key and the whitelist come from the config file. Write one with
'skywire dmsg pty host confgen'. 'skywire cli pty host' does the same
without a config file.`,
		SilenceErrors:         true,
		SilenceUsage:          true,
		DisableSuggestions:    true,
		DisableFlagsInUseLine: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			if addr == "" {
				return fmt.Errorf("--addr is required for tcp mode (e.g. --addr :2022)")
			}
			return delegateRun(target, []string{"--no-dmsg", "--tcplisten", addr, "--confpath", conf})
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "",
		"TCP bind address (required, e.g. ':2022' or '0.0.0.0:2022')")
	cmd.Flags().StringVarP(&conf, "confpath", "c", "./config.json", "config file with the secret key and the whitelist")
	return cmd
}

// Execute is the entry point of the standalone binary (cmd/apps/pty/pty.go). `skywire app
// pty` goes through the Execute in cmd/skywire/commands/root.go and does not call this.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
