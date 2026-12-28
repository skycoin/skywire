// Package commands cmd/skywire/commands/root.go c4-vis-cli
package commands

import (
	"fmt"
	"log"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/0magnet/calvin"
	"github.com/spf13/cobra"

	pty "github.com/skycoin/skywire/cmd/apps/pty/commands"
	sc "github.com/skycoin/skywire/cmd/apps/skychat/commands"
	scw "github.com/skycoin/skywire/cmd/apps/skycoin-web/commands" // registers skycoin-web as an internal launcher app + `skywire app skycoin web`
	xc "github.com/skycoin/skywire/cmd/apps/skydex-client/commands"
	xm "github.com/skycoin/skywire/cmd/apps/skydex-market/commands"
	sdns "github.com/skycoin/skywire/cmd/apps/skydns/commands"
	sm "github.com/skycoin/skywire/cmd/apps/skymail/commands"
	snc "github.com/skycoin/skywire/cmd/apps/skynet-client/commands"
	sn "github.com/skycoin/skywire/cmd/apps/skynet/commands"
	ssc "github.com/skycoin/skywire/cmd/apps/skysocks-client/commands"
	ss "github.com/skycoin/skywire/cmd/apps/skysocks/commands"
	vpnc "github.com/skycoin/skywire/cmd/apps/vpn-client/commands"
	vpnr "github.com/skycoin/skywire/cmd/apps/vpn-router/commands"
	vpns "github.com/skycoin/skywire/cmd/apps/vpn-server/commands"
	cxo "github.com/skycoin/skywire/cmd/cxo/commands"
	dmsg "github.com/skycoin/skywire/cmd/dmsg/dmsg/commands"
	dmsgprobe "github.com/skycoin/skywire/cmd/dmsg/dmsgprobe/commands"
	hostbridge "github.com/skycoin/skywire/cmd/hostbridge/commands"
	scli "github.com/skycoin/skywire/cmd/skywire-cli/commands"
	visor "github.com/skycoin/skywire/cmd/skywire-visor/commands"
	"github.com/skycoin/skywire/cmd/skywire/commands/doc"
	"github.com/skycoin/skywire/cmd/skywire/tui"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/flags"
)

var (
	bv bool
	di bool
)

func init() {
	appsCmd.AddCommand(
		vpns.RootCmd,
		vpnc.RootCmd,
		vpnr.RootCmd,
		sdns.RootCmd,
		ssc.RootCmd,
		ss.RootCmd,
		sc.RootCmd,
		sm.RootCmd,
		sn.RootCmd,
		snc.RootCmd,
		xm.RootCmd,
		xc.RootCmd,
		pty.RootCmd,
		scw.RootCmd,
		skysocksPairCmd,
		vpnPairCmd,
		skynetPairCmd,
	)
	// Apply coloredcobra to each subtree root, since cc.Init does not recurse and `skywire
	// cli` would render without colors.
	for _, sub := range []*cobra.Command{scli.RootCmd, dmsg.RootCmd, visor.RootCmd, cxo.RootCmd} {
		flags.InitStyle(sub)
	}

	// cliutil is left to `skywire cli util`, as adding it here needs a GroupID mirror that
	// leaks into the cli help layout.
	RootCmd.AddCommand(
		visor.RootCmd,
		scli.RootCmd,
		dmsg.RootCmd,
		cxo.RootCmd,
		appsCmd,
		doc.RootCmd,
		hostbridge.RootCmd,
	)
	serviceCmdAdd(RootCmd)

	// Register --json, --jq, --shape and `--help --json` on the binary root so top-level
	// commands have them too.
	cliout.RegisterOutputFlags(RootCmd)
	cliout.SetJSONHelp(RootCmd)

	visor.RootCmd.Long = calvin.AsciiFont("skywire-visor")
	dmsg.RootCmd.Use = "dmsg"
	// Hide `dmsg pty` since `skywire app pty` is the surface here. The old path still works
	// for existing scripts.
	dmsg.DmsgptyCmd.Hidden = true
	// Hide `dmsg probe` because `skywire cli dmsg probe` is richer. It stays callable.
	dmsgprobe.RootCmd.Hidden = true

	scli.RootCmd.Use = "cli"
	visor.RootCmd.Use = "visor"
	// vpn server and client are now `app vpn {serve,client}`. Legacy commands stay mounted
	// but hidden.
	vpns.RootCmd.Use = "vpn-server"
	vpns.RootCmd.Hidden = true
	vpnc.RootCmd.Use = "vpn-client"
	vpnc.RootCmd.Hidden = true
	vpnr.RootCmd.Use = "vpn-router"
	vpnr.RootCmd.Hidden = true
	// skysocks is now `app skysocks {serve,client}`. Legacy commands stay hidden so operator
	// scripts keep working.
	ssc.RootCmd.Use = "skysocks-client"
	ssc.RootCmd.Hidden = true
	ss.RootCmd.Use = "skysocks-srv"
	ss.RootCmd.Hidden = true
	sc.RootCmd.Use = "skychat"
	// skynet is now `app skynet {srv,client}`. Legacy commands stay mounted but hidden.
	sn.RootCmd.Use = "skynet-srv"
	sn.RootCmd.Hidden = true
	snc.RootCmd.Use = "skynet-client"
	snc.RootCmd.Hidden = true

	// --all reveals hidden subcommands (e.g., autoconfig)
	RootCmd.Flags().BoolVar(&skyShowAll, "all", false, "show all subcommands (including hidden)")
	RootCmd.Flags().MarkHidden("all") //nolint:errcheck,gosec

	modifySubcommands(RootCmd)
	if fmt.Sprintf("%v", buildinfo.DebugBuildInfo()) != "" {
		RootCmd.Flags().BoolVarP(&di, "info", "d", false, "print runtime/debug.BuildInfo")
	}
	if fmt.Sprintf("%v", buildinfo.DBIVersion()) != "" {
		RootCmd.Flags().BoolVarP(&bv, "bv", "b", false, "print runtime/debug.BuildInfo.Main.Version")
	}
}

func modifySubcommands(cmd *cobra.Command) {
	for i := range cmd.Commands() {
		cmd.Commands()[i].Version = ""
		cmd.Commands()[i].SilenceErrors = true
		cmd.Commands()[i].SilenceUsage = true
		cmd.Commands()[i].DisableSuggestions = true
		cmd.Commands()[i].DisableFlagsInUseLine = true
		modifySubcommands(cmd.Commands()[i]) // recursion
	}
}

var skyShowAll bool

// RootCmd contains literally every 'command' from four repos here
var RootCmd = &cobra.Command{
	Use: "skywire",
	Long: func() (ret string) {
		ret = calvin.AsciiFont("skywire")
		if buildinfo.DBIVersion() != "" {
			ret += fmt.Sprintf("\n%v", buildinfo.DBIVersion())
		} else {
			ret += fmt.Sprintf("\nskywire version %v", buildinfo.Version())
		}
		if buildinfo.Go() != "unknown" && buildinfo.Go() != "" {
			ret += "\nbuilt with " + buildinfo.Go()
			if buildinfo.Date() != "unknown" && buildinfo.Date() != "" {
				ret += " on " + buildinfo.Date()
			}
		}
		return ret
	}(),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(cmd *cobra.Command, _ []string) {
		if skyShowAll {
			for _, sub := range cmd.Commands() {
				sub.Hidden = false
			}
			cmd.Flags().MarkHidden("help") //nolint:errcheck,gosec
			cmd.Help()                     //nolint:errcheck,gosec
			return
		}
		if di {
			cmdutil.Printf("%v\n", buildinfo.DebugBuildInfo())
			return
		}
		if bv {
			cmdutil.Printf("%v\n", buildinfo.DBIVersion())
			return
		}
		if err := cmd.Help(); err != nil {
			log.Printf("Failed to print help: %v", err)
		}
	},
}

var appsCmd = &cobra.Command{
	Use:   "app",
	Short: "skywire native applications",
	Long:  calvin.AsciiFont("apps"),
}

// Execute executes root CLI command.
func Execute() {
	// Wire help last, once all subcommands exist, as InitRain and tui.Install require.
	// InstallHelpTree goes first so its commands get wrapped too.
	flags.InstallHelpTree(RootCmd)
	flags.InitRain(RootCmd)
	tui.Install(RootCmd)
	cmdutil.RunRoot(RootCmd)
}
