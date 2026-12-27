// Package commands cmd/svc/conf/commands/root.go c4-net-discovery
package commands

import (
	"encoding/json"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/deployment"
)

func init() {
	RootCmd.AddCommand(
		ServicesConfCmd,
		DmsghttpConfCmd,
		HTTPConfCmd,
	)
}

// RootCmd is the root command
var RootCmd = &cobra.Command{
	Use:                   "conf",
	Short:                 `print json config files`,
	Long:                  `print json config files`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
}

// ServicesConfCmd is the command to print the full services-config.json
// (both HTTP and DMSG endpoints).
var ServicesConfCmd = &cobra.Command{
	Use:                   "svcconf",
	Short:                 `print services-config.json file`,
	Long:                  `print the full services-config.json (HTTP + DMSG endpoints)`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Run: func(_ *cobra.Command, _ []string) {
		cmdutil.Printf("%s\n", string(deployment.ServicesJSON))
	},
}

// DmsghttpConfCmd prints the DMSG-only subset of the deployment config, for use with
// SKYDEPLOY to force a visor to reach services only over DMSG.
var DmsghttpConfCmd = &cobra.Command{
	Use:                   "dmsgconf",
	Short:                 `print DMSG-only deployment config`,
	Long:                  `print the DMSG-only subset of services-config.json (http fields stripped)`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Run: func(_ *cobra.Command, _ []string) {
		printFilteredJSON(false, true)
	},
}

// HTTPConfCmd prints the HTTP-only subset of the deployment config, for environments
// without DMSG or to diagnose HTTP-only fallback.
var HTTPConfCmd = &cobra.Command{
	Use:                   "httpconf",
	Short:                 `print HTTP-only deployment config`,
	Long:                  `print the HTTP-only subset of services-config.json (dmsg fields stripped)`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Run: func(_ *cobra.Command, _ []string) {
		printFilteredJSON(true, false)
	},
}

// printFilteredJSON prints the deployment Services filtered by scheme. It keeps the
// {"prod": ...} wrapper so the output matches the shape of services-config.json.
func printFilteredJSON(keepHTTP, keepDmsg bool) {
	prodFiltered := filterServices(deployment.Prod, keepHTTP, keepDmsg)

	wrapper := struct {
		Prod deployment.Services `json:"prod"`
	}{
		Prod: prodFiltered,
	}
	out, err := json.MarshalIndent(wrapper, "", "  ")
	if err != nil {
		cmdutil.Fatal(err)
	}
	cmdutil.Printf("%s\n", string(out))
}

// filterServices returns a copy of svc with the http fields, dmsg fields or both zeroed.
// PubKey slices and stun/dns lists are always kept, as they are not scheme-specific.
func filterServices(svc deployment.Services, keepHTTP, keepDmsg bool) deployment.Services {
	out := svc
	if !keepHTTP {
		out.DmsgDiscovery = ""
		out.TransportDiscovery = ""
		out.AddressResolver = ""
		out.RouteFinder = ""
		out.ServiceDiscovery = ""
		out.GeoIP = ""
		out.RewardSystem = ""
	}
	if !keepDmsg {
		out.ConfDmsg = ""
		out.DmsgServers = nil
		out.DmsgDiscoveryDmsg = ""
		out.TransportDiscoveryDmsg = ""
		out.AddressResolverDmsg = ""
		out.RouteFinderDmsg = ""
		out.ServiceDiscoveryDmsg = ""
		out.RewardSystemDmsg = ""
	}
	return out
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
