//go:build js && wasm

// Package commands cmd/skywire/commands/deskhost_js.go c4-vis-cli
//
// `skywire desk-host` installs the desk's DOM surfaces (pkg/wasmhv/deskhost) and parks, as
// returning would drop its functions. It runs no visor and no autoconfig.
package commands

import (
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/wasmhv/deskhost"
)

var deskHostRole string

func init() {
	deskHostCmd.Flags().StringVar(&deskHostRole, "role", "auto", "which surfaces to install: shell|browser|auto")
	RootCmd.AddCommand(deskHostCmd)
}

var deskHostCmd = &cobra.Command{
	Use:    "desk-host",
	Short:  "run the desk's in-page surfaces (browser build only)",
	Hidden: true,
	Run: func(_ *cobra.Command, _ []string) {
		deskhost.Run(deskHostRole)
	},
}
