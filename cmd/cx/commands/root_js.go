//go:build js && wasm

// Package commands cmd/cx/commands/root_js.go c4-app-cx
//
// The browser build leaves cx out. It added 1.9 MB gzipped to the wasm
// visor, and cx build and cx cores need a Go toolchain the browser has not got.
package commands

import (
	"errors"

	"github.com/spf13/cobra"
)

// RootCmd is the `skywire cx` command group, which fails in the browser build.
var RootCmd = &cobra.Command{
	Use:                "cx",
	Short:              "Compile and run CX programs",
	DisableFlagParsing: true,
	SilenceUsage:       true,
	RunE: func(_ *cobra.Command, _ []string) error {
		return errors.New("cx is not in the browser build of skywire, run it in a native skywire")
	},
}

// AppRegister registers no cx app, since cx is not in the browser build.
func AppRegister() {}
