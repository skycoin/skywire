// Package commands cmd/skywire/commands/app_delegate.go c4-vis-cli
//
// Builds wrappers for `app <pair> {serve,client}` that call the target's Run directly,
// since target.Execute recurses until stack overflow. --help is intercepted.
package commands

import (
	"github.com/spf13/cobra"
)

func newDelegateAppCmd(use, short string, target *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:                   use,
		Short:                 short,
		DisableFlagParsing:    true,
		SilenceErrors:         true,
		SilenceUsage:          true,
		DisableSuggestions:    true,
		DisableFlagsInUseLine: true,
		RunE: func(_ *cobra.Command, args []string) error {
			for _, a := range args {
				if a == "--help" || a == "-h" {
					return target.Help()
				}
			}
			if err := target.ParseFlags(args); err != nil {
				return err
			}
			remaining := target.Flags().Args()
			if target.RunE != nil {
				return target.RunE(target, remaining)
			}
			if target.Run != nil {
				target.Run(target, remaining)
			}
			return nil
		},
	}
}
