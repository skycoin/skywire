//go:build js && wasm

// Package clirsync cmd/skywire-cli/commands/rsync/rsync_js.go c4-vis-cli
package clirsync

import (
	"errors"

	"github.com/spf13/cobra"
)

var errBrowser = errors.New("rsync does not work in the browser; use skywire cli scp")

// RootCmd names what to use instead.
var RootCmd = &cobra.Command{
	Use:                "rsync",
	Short:              "Copy only what changed (not in the browser)",
	DisableFlagParsing: true,
	RunE:               func(*cobra.Command, []string) error { return errBrowser },
}

// ServerCmd is not started in the browser.
var ServerCmd = &cobra.Command{
	Use:    "rsync-server",
	Hidden: true,
	RunE:   func(*cobra.Command, []string) error { return errBrowser },
}

// ServerSetup has nothing to add here.
func ServerSetup() {}
