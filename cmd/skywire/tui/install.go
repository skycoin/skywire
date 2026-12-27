// Package tui cmd/skywire/tui/install.go c4-vis-cli
package tui

import (
	"os"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/skycoin/skywire/pkg/cliout"
)

// FlagName is the flag that opens the browser.
const FlagName = "tui"

// running stops the browser from re-entering itself, since the right pane calls the help
// function, which is this one.
var running bool

// Install adds --tui to root by hooking help, which covers `--tui` and `--help --tui`.
// Call it last, after anything else that wraps help.
func Install(root *cobra.Command) {
	var enabled bool
	root.PersistentFlags().BoolVar(&enabled, FlagName, false,
		"browse commands and help interactively")

	// Wrap every command (some set their own help), children before parents, or a parent's
	// wrapper gets wrapped again.
	eachDeepestFirst(root, func(c *cobra.Command) {
		def := c.HelpFunc()
		c.SetHelpFunc(func(c *cobra.Command, args []string) {
			if !enabled || running || cliout.MachineMode(c) || !interactive() {
				def(c, args)
				return
			}
			running = true
			defer func() { running = false }()

			if err := Run(root, c); err != nil {
				// A browser that could not start is not a reason to withhold
				// the help that was asked for.
				cmdutil.Eprintln("tui:", err) //nolint:errcheck
				def(c, args)
			}
		})
	})
}

// eachDeepestFirst calls fn for every command in the tree, children before
// parents.
func eachDeepestFirst(c *cobra.Command, fn func(*cobra.Command)) {
	for _, sub := range c.Commands() {
		eachDeepestFirst(sub, fn)
	}
	fn(c)
}

// interactive reports whether there is someone at the other end to press keys.
// `skywire --tui | cat` and `--tui` in a script get the help text.
func interactive() bool {
	return term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stdin.Fd()))
}
