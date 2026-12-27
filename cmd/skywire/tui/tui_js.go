//go:build js && wasm

// Package tui cmd/skywire/tui/tui_js.go c4-vis-cli
//
// js/wasm stub for the console, which needs child processes. Run errors and install.go
// falls back to plain help.
package tui

import (
	"errors"

	"github.com/spf13/cobra"
)

// Run reports that the interactive console is unavailable in the browser build.
func Run(_, _ *cobra.Command) error {
	return errors.New("interactive console is not available in the browser build")
}
