//go:build (windows && !tinygo) || darwin

// Package commands cmd/skywire/commands/service_run.go c4-vis-cli
package commands

import (
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/hostservice"
)

// serviceRunCmdAdd adds the command that runs at the login of a user.
func serviceRunCmdAdd(parent *cobra.Command) {
	parent.AddCommand(&cobra.Command{
		Use:    "run",
		Short:  "Run the service of the current user in the foreground",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE:   func(*cobra.Command, []string) error { return hostservice.UserRun() },
	})
}
