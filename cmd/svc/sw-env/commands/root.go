// Package commands cmd/svc/sw-env/commands/root.go c4-net-discovery
package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/0magnet/calvin"
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/buildinfo"
	cfg "github.com/skycoin/skywire/pkg/serviceconfig"
)

// RootCmd contains the root command
var RootCmd = &cobra.Command{
	Use: func() string {
		return strings.Split(filepath.Base(strings.ReplaceAll(strings.ReplaceAll(fmt.Sprintf("%v", os.Args), "[", ""), "]", "")), " ")[0]
	}(),
	Short:                 "skywire environment generator",
	Long:                  calvin.AsciiFont("sw-env"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	RunE: func(cmd *cobra.Command, _ []string) error {
		switch {
		case publicFlag:
			cmdutil.Println(cfg.PrintJSON(cfg.DefaultPublicEnv()))
		case localFlag:
			cmdutil.Println(cfg.PrintJSON(cfg.DefaultLocalEnv()))
		case dockerFlag:
			cmdutil.Println(cfg.PrintJSON(cfg.DefaultDockerizedEnv(dockerNetwork)))
		default:
			if err := cmd.Help(); err != nil {
				return err
			}
			return errors.New("choose an environment with --public, --local or --docker")
		}
		return nil
	},
}

var (
	publicFlag    bool
	localFlag     bool
	dockerFlag    bool
	dockerNetwork string
)

func init() {
	RootCmd.AddCommand(
		visorCmd,
		dmsgCmd,
		setupCmd,
	)
	RootCmd.Flags().BoolVarP(&publicFlag, "public", "p", false, "Environment with public skywire-services")
	RootCmd.Flags().BoolVarP(&localFlag, "local", "l", false, "Environment with skywire-services on localhost")
	RootCmd.Flags().BoolVarP(&dockerFlag, "docker", "d", false, "Environment with dockerized skywire-services")
	RootCmd.Flags().StringVarP(&dockerNetwork, "network", "n", "SKYNET", "Docker network to use\n\r")
}

var visorCmd = &cobra.Command{
	Use:   "visor",
	Short: "Generate config for skywire-visor",
	Run: func(_ *cobra.Command, _ []string) {
		cmdutil.Println(cfg.PrintJSON(cfg.DefaultPublicVisorConfig()))
	},
}

var dmsgCmd = &cobra.Command{
	Use:   "dmsg",
	Short: "Generate config for dmsg-server",
	Run: func(_ *cobra.Command, _ []string) {
		cmdutil.Println(cfg.PrintJSON(cfg.EmptyDmsgServerConfig()))
	},
}

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Generate config for setup node",
	Run: func(_ *cobra.Command, _ []string) {
		cmdutil.Println(cfg.PrintJSON(cfg.EmptySetupNodeConfig()))
	},
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
