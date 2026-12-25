// Package commands cmd/skywire-cli/commands/root.go c4-vis-cli
package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/0magnet/calvin"
	"github.com/spf13/cobra"

	cliasync "github.com/skycoin/skywire/cmd/skywire-cli/commands/async"
	clicompletion "github.com/skycoin/skywire/cmd/skywire-cli/commands/completion"
	cliconfig "github.com/skycoin/skywire/cmd/skywire-cli/commands/config"
	clicontacts "github.com/skycoin/skywire/cmd/skywire-cli/commands/contacts"
	clidmsg "github.com/skycoin/skywire/cmd/skywire-cli/commands/dmsg"
	cligot "github.com/skycoin/skywire/cmd/skywire-cli/commands/got"
	cligotop "github.com/skycoin/skywire/cmd/skywire-cli/commands/gotop"
	clihv "github.com/skycoin/skywire/cmd/skywire-cli/commands/hv"
	clilog "github.com/skycoin/skywire/cmd/skywire-cli/commands/log"
	climail "github.com/skycoin/skywire/cmd/skywire-cli/commands/mail"
	climdisc "github.com/skycoin/skywire/cmd/skywire-cli/commands/mdisc"
	cliskysocksc "github.com/skycoin/skywire/cmd/skywire-cli/commands/proxy"
	clipty "github.com/skycoin/skywire/cmd/skywire-cli/commands/pty"
	clipv "github.com/skycoin/skywire/cmd/skywire-cli/commands/pv"
	clirelease "github.com/skycoin/skywire/cmd/skywire-cli/commands/release"
	cliresolver "github.com/skycoin/skywire/cmd/skywire-cli/commands/resolver"
	clireward "github.com/skycoin/skywire/cmd/skywire-cli/commands/reward"
	clirg "github.com/skycoin/skywire/cmd/skywire-cli/commands/rg"
	cliroute "github.com/skycoin/skywire/cmd/skywire-cli/commands/route"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	clirsync "github.com/skycoin/skywire/cmd/skywire-cli/commands/rsync"
	clisd "github.com/skycoin/skywire/cmd/skywire-cli/commands/sd"
	cliserve "github.com/skycoin/skywire/cmd/skywire-cli/commands/serve"
	cliskychat "github.com/skycoin/skywire/cmd/skywire-cli/commands/skychat"
	cliskycoin "github.com/skycoin/skywire/cmd/skywire-cli/commands/skycoin"
	cliskynet "github.com/skycoin/skywire/cmd/skywire-cli/commands/skynet"
	clisurvey "github.com/skycoin/skywire/cmd/skywire-cli/commands/survey"
	clisvc "github.com/skycoin/skywire/cmd/skywire-cli/commands/svc"
	clitp "github.com/skycoin/skywire/cmd/skywire-cli/commands/tp"
	clitps "github.com/skycoin/skywire/cmd/skywire-cli/commands/tps"
	cliut "github.com/skycoin/skywire/cmd/skywire-cli/commands/ut"
	cliutil "github.com/skycoin/skywire/cmd/skywire-cli/commands/util"
	cliversion "github.com/skycoin/skywire/cmd/skywire-cli/commands/version"
	clivisor "github.com/skycoin/skywire/cmd/skywire-cli/commands/visor"
	clivpn "github.com/skycoin/skywire/cmd/skywire-cli/commands/vpn"
	cliwisp "github.com/skycoin/skywire/cmd/skywire-cli/commands/wisp"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/flags"
)

// Command groups for the root help output. Each GroupID must match
// the string assigned to a subcommand's GroupID below. Cobra sorts
// commands alphabetically within each group automatically.
const (
	groupConfig    = "config"
	groupVisor     = "visor"
	groupApps      = "apps"
	groupNet       = "net"
	groupDiscovery = "discovery"
	groupRewards   = "rewards"
	groupUtil      = "util"
)

func init() {
	RootCmd.AddGroup(
		&cobra.Group{ID: groupConfig, Title: "Configuration:"},
		&cobra.Group{ID: groupVisor, Title: "Visor:"},
		&cobra.Group{ID: groupApps, Title: "Apps:"},
		&cobra.Group{ID: groupNet, Title: "Networking:"},
		&cobra.Group{ID: groupDiscovery, Title: "Discovery & lookups:"},
		&cobra.Group{ID: groupRewards, Title: "Rewards:"},
		&cobra.Group{ID: groupUtil, Title: "Utilities:"},
	)

	// Assign each subcommand to its group. Keeping this as an explicit
	// table rather than editing every subpackage's RootCmd keeps the
	// group taxonomy in one place and makes it trivial to re-shuffle.
	cliconfig.RootCmd.GroupID = groupConfig

	clivisor.RootCmd.GroupID = groupVisor
	cligotop.RootCmd.GroupID = groupVisor
	cliresolver.RootCmd.GroupID = groupVisor
	climail.RootCmd.GroupID = groupVisor
	clicontacts.RootCmd.GroupID = groupVisor
	cliasync.RootCmd.GroupID = groupNet
	cliserve.RootCmd.GroupID = groupNet
	cliwisp.RootCmd.GroupID = groupNet

	clivpn.RootCmd.GroupID = groupApps
	cliskysocksc.RootCmd.GroupID = groupApps
	cliskychat.RootCmd.GroupID = groupApps
	cliskynet.RootCmd.GroupID = groupApps
	clipty.RootCmd.GroupID = groupApps

	clitp.RootCmd.GroupID = groupNet
	clitps.RootCmd.GroupID = groupNet
	cliroute.RootCmd.GroupID = groupNet
	clirg.RootCmd.GroupID = groupNet
	clidmsg.RootCmd.GroupID = groupNet
	clidmsg.ScpCmd.GroupID = groupNet
	clidmsg.CatCmd.GroupID = groupNet
	clirsync.RootCmd.GroupID = groupNet

	clisd.RootCmd.GroupID = groupDiscovery
	climdisc.RootCmd.GroupID = groupDiscovery
	cliut.RootCmd.GroupID = groupDiscovery
	clipv.RootCmd.GroupID = groupDiscovery
	clisvc.RootCmd.GroupID = groupDiscovery

	clireward.RootCmd.GroupID = groupRewards
	clilog.RootCmd.GroupID = groupRewards
	clisurvey.RootCmd.GroupID = groupRewards

	cliutil.RootCmd.GroupID = groupUtil
	cligot.RootCmd.GroupID = groupUtil
	cliversion.RootCmd.GroupID = groupUtil
	clirelease.RootCmd.GroupID = groupUtil

	// Install flag-aware `help` command (supports -r/-t/-d). Covers
	// the case where `skywire cli` is invoked as a subcommand of the
	// combined `skywire` binary; the standalone `skywire-cli` binary
	// installs it separately via its own main.InitFlags call.
	flags.InstallHelp(RootCmd)

	RootCmd.AddCommand(
		cliconfig.RootCmd,
		clidmsg.RootCmd,
		clidmsg.ScpCmd,
		clidmsg.CatCmd,
		clirsync.RootCmd,
		clihv.RootCmd,
		cligotop.RootCmd,
		clivisor.RootCmd,
		clivpn.RootCmd,
		cliut.RootCmd,
		cliskynet.RootCmd,
		clireward.RootCmd,
		clisurvey.RootCmd,
		cliroute.RootCmd,
		clirg.RootCmd,
		clitp.RootCmd,
		clitps.RootCmd,
		climdisc.RootCmd,
		clisd.RootCmd,
		cliskychat.RootCmd,
		clipty.RootCmd,
		cliskycoin.RootCmd,
		clicompletion.RootCmd,
		clilog.RootCmd,
		cliskysocksc.RootCmd,
		cliresolver.RootCmd,
		climail.RootCmd,
		clicontacts.RootCmd,
		cliasync.RootCmd,
		cliserve.RootCmd,
		cliwisp.RootCmd,
		clipv.RootCmd,
		clisvc.RootCmd,
		cliutil.RootCmd,
		cligot.RootCmd,
		cliversion.RootCmd,
		clirelease.RootCmd,

		// Top-level shortcuts: high-traffic verbs reachable without
		// the `visor` middle word. Long forms keep working at
		// `cli visor pk`, `cli visor info`, `cli visor halt`.
		pkCmd,
		statusCmd,
		haltCmd,
	)
	// --json / --jq / --shape output flags, shared with the top-level
	// `skywire` binary so both roots behave identically.
	cliout.RegisterOutputFlags(RootCmd)
	RootCmd.PersistentFlags().IntVar(&clirpc.Timeout, "timeout", 30, "RPC timeout in seconds (0 = unlimited)")
	RootCmd.PersistentFlags().MarkHidden("timeout") //nolint:errcheck,gosec

	// --via runs the command against a REMOTE visor while still
	// using --rpc as the local endpoint. The local visor proxies
	// the call to <pk>:
	//   --via dmsg://<pk>   — local visor opens a dmsg stream and
	//                         bridges bytes; CLI runs net/rpc on
	//                         the bridged conn.
	//   --via skynet://<pk> — local visor proxies via
	//                         TransportRPCCall (route ID 0).
	//   --via hv://<pk>     — local visor, as hypervisor, tunnels over
	//                         the RPC conn it holds to managed visor <pk>.
	// Blank by default — every command behaves exactly as before
	// when --via isn't set.
	RootCmd.PersistentFlags().StringVar(&clirpc.Via, "via", "", "remote visor target — `auto://<pk>` (skynet, then dmsg after 5s), `dmsg://<pk>`, `skynet://<pk>` or `hv://<pk>` (a visor attached to the local hypervisor)")

	// --all reveals hidden flags and subcommands
	RootCmd.Flags().BoolVar(&cliShowAll, "all", false, "show all flags and subcommands (including hidden)")
	RootCmd.Flags().MarkHidden("all") //nolint:errcheck,gosec

	// `--help --json` describes the command (name, path, flags, subtree) as a
	// machine-readable value instead of human help. Shared with the top-level
	// binary via cliout so every command under either root supports it.
	cliout.SetJSONHelp(RootCmd)
}

var cliShowAll bool

// cliHiddenFlags are persistent flags hidden by default, revealed by --all.
var cliHiddenFlags = []string{"timeout"}

// RootCmd is the root command for skywire-cli
var RootCmd = &cobra.Command{
	Use: func() string {
		return strings.Split(filepath.Base(strings.ReplaceAll(strings.ReplaceAll(fmt.Sprintf("%v", os.Args), "[", ""), "]", "")), " ")[0]
	}(),
	Short:                 "Command Line Interface for skywire",
	Long:                  calvin.AsciiFont("skywire-cli"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	// Reject leftover positional args (i.e. an unknown subcommand).
	// The standalone `skywire-cli` binary already errors on
	// `skywire-cli bogus` because cobra's legacyArgs does subcommand
	// checking for a parent-less root. Under the combined `skywire`
	// binary `cli` has a parent, so legacyArgs lets the unknown arg
	// through, and cobra's `!Runnable()` check fires BEFORE arg
	// validation — so a non-runnable `cli` returns ErrHelp and prints
	// the ASCII banner instead of an error. Making `cli` runnable (RunE
	// below) means ValidateArgs runs first; NoArgs then rejects the
	// stray arg, so `skywire cli bogus` errors cleanly like standalone.
	Args: cobra.NoArgs,
	// Runnable so cobra reaches arg validation instead of short-
	// circuiting to ErrHelp (see Args note). With no args this just
	// prints help — the same output the previous not-runnable ErrHelp
	// path produced for a bare `cli` / `skywire cli`.
	RunE: func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	},
	PreRun: func(cmd *cobra.Command, _ []string) {
		if cliShowAll {
			for _, name := range cliHiddenFlags {
				if f := cmd.Root().PersistentFlags().Lookup(name); f != nil {
					f.Hidden = false
				}
			}
			for _, sub := range cmd.Root().Commands() {
				sub.Hidden = false
			}
			cmd.Flags().MarkHidden("help") //nolint:errcheck,gosec
			cmd.Help()                     //nolint:errcheck,gosec
			cmdutil.Exit(0)
		}
	},
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
