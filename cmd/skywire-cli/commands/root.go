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

// Command groups for the root help. Each GroupID must match the one assigned below.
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

	// Groups are assigned in one table here rather than in each subpackage.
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

	// Install the `help` command with -r/-t/-d for `skywire cli`. The standalone binary does it
	// in main.InitFlags.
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

		// Top-level shortcuts for common verbs. The `cli visor` forms still work.
		pkCmd,
		statusCmd,
		haltCmd,
	)
	// --json / --jq / --shape output flags, shared with the top-level
	// `skywire` binary so both roots behave identically.
	cliout.RegisterOutputFlags(RootCmd)
	RootCmd.PersistentFlags().IntVar(&clirpc.Timeout, "timeout", 30, "RPC timeout in seconds (0 = unlimited)")
	RootCmd.PersistentFlags().MarkHidden("timeout") //nolint:errcheck,gosec

	// --via runs the command on a remote visor through the local one, by dmsg://, skynet:// or
	// hv://<pk>. Blank changes nothing.
	RootCmd.PersistentFlags().StringVar(&clirpc.Via, "via", "", "remote visor target — `auto://<pk>` (skynet, then dmsg after 5s), `dmsg://<pk>`, `skynet://<pk>` or `hv://<pk>` (a visor attached to the local hypervisor)")

	// --all reveals hidden flags and subcommands
	RootCmd.Flags().BoolVar(&cliShowAll, "all", false, "show all flags and subcommands (including hidden)")
	RootCmd.Flags().MarkHidden("all") //nolint:errcheck,gosec

	// `--help --json` describes the command as a machine-readable value.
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
	// NoArgs rejects unknown subcommands. Under `skywire`, this works only because `cli` is
	// runnable (RunE below), else cobra prints help first.
	Args: cobra.NoArgs,
	// Runnable so cobra validates args (see Args above). With no args it prints help.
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
