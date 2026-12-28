//go:build !js && !android

// Package commands cmd/skywire/commands/service.go c4-vis-cli
package commands

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/flags"
	"github.com/skycoin/skywire/pkg/hostservice"
)

// Exit codes of `service status`, the same as those of systemctl status.
const (
	serviceExitStopped      = 3
	serviceExitNotInstalled = 4
)

var serviceUser bool

var serviceCmd = &cobra.Command{
	Use:   "service",
	Short: "Start and stop Skywire as a service, now and at boot",
	Long: `
  Start and stop Skywire as a service, now and at boot

  It uses systemd on Linux, launchd on macOS and the service manager on Windows,
  where the service is named "skywire" too. The service of the computer needs root
  or administrator rights.

  With --user it is the service of the current user, which needs no rights and
  starts at login. The VPN client does not work in it on Windows.`,
}

// serviceCmdAdd adds `skywire service` to root.
func serviceCmdAdd(root *cobra.Command) {
	serviceCmd.PersistentFlags().BoolVar(&serviceUser, "user", false, "the service of the current user")
	for _, c := range []struct {
		use, short, done string
		run              func(hostservice.Service) error
	}{
		{"start", "Start the service now", "started", hostservice.Service.Start},
		{"stop", "Stop the service now", "stopped", hostservice.Service.Stop},
		{"restart", "Stop the service and start it again", "restarted", hostservice.Service.Restart},
		{"enable", "Start the service at each boot", "starts at boot", hostservice.Service.Enable},
		{"disable", "Do not start the service at boot", "does not start at boot", hostservice.Service.Disable},
	} {
		serviceCmd.AddCommand(&cobra.Command{
			Use:   c.use,
			Short: c.short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				if err := c.run(hostservice.Service{User: serviceUser}); err != nil {
					return err
				}
				return cliout.Print(cmd, serviceDone{c.done})
			},
		})
	}
	serviceCmd.AddCommand(serviceStatusCmd)
	serviceInstallerCmdAdd(serviceCmd)
	serviceRunCmdAdd(serviceCmd)
	flags.InitStyle(serviceCmd)
	root.AddCommand(serviceCmd)
}

// serviceDone is what a command changed.
type serviceDone struct {
	Service string `json:"service"`
}

func (d serviceDone) String() string { return "skywire service: " + d.Service }

type serviceStatus struct{ hostservice.Status }

func (s serviceStatus) String() string {
	boot := "does not start at boot"
	if s.Boot {
		boot = "starts at boot"
	}
	return fmt.Sprintf("skywire service: %s, %s", s.State, boot)
}

var serviceStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show whether the service runs and starts at boot",
	Long: `
  Show whether the service runs and starts at boot

  The exit code is 0 when it runs, 3 when it is stopped and 4 when it is not
  installed, as with systemctl status.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		status, err := hostservice.Service{User: serviceUser}.Status()
		if errors.Is(err, hostservice.ErrNotInstalled) {
			cmdutil.Eprintln(err)
			cmdutil.Exit(serviceExitNotInstalled)
		}
		if err != nil {
			return err
		}
		if err := cliout.Print(cmd, serviceStatus{status}); err != nil {
			return err
		}
		if !status.Running {
			cmdutil.Exit(serviceExitStopped)
		}
		return nil
	},
}
