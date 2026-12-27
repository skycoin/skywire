// Package commands cmd/skywire-cli/commands/shortcuts.go c4-vis-cli
//
// Top-level shortcuts (pk, status, halt) wrap the visor subcommands, each as its own
// *cobra.Command for its own GroupID. `hv` is omitted as its subtree does not fit.
package commands

import (
	"github.com/spf13/cobra"

	clivisor "github.com/skycoin/skywire/cmd/skywire-cli/commands/visor"
)

func init() {
	statusCmd.GroupID = groupVisor
	pkCmd.GroupID = groupVisor
	haltCmd.GroupID = groupVisor
	// Add dnslabel to the shortcut too, since its separate *cobra.Command does not inherit
	// the visor pkCmd's children.
	pkCmd.AddCommand(clivisor.PKDNSLabelCmd)
}

// statusCmd is `skywire cli status` — equivalent to `cli visor info`.
var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Summary of visor info (alias for `cli visor info`)",
	Long:  "\n  Summary of visor info — same as `skywire cli visor info`.",
	Run:   clivisor.SummaryCmd.Run,
}

// pkCmd is `skywire cli pk` — equivalent to `cli visor pk`.
var pkCmd = &cobra.Command{
	Use:   "pk",
	Short: "Public key of the visor (alias for `cli visor pk`)",
	Long:  "\n  Public key of the visor — same as `skywire cli visor pk`.",
	Run:   clivisor.PKCmd.Run,
}

// haltCmd is `skywire cli halt` — equivalent to `cli visor halt`.
var haltCmd = &cobra.Command{
	Use:   "halt",
	Short: "Stop a running visor (alias for `cli visor halt`)",
	Long:  "\n  Stop a running visor — same as `skywire cli visor halt`.",
	Run:   clivisor.HaltCmd.Run,
}
