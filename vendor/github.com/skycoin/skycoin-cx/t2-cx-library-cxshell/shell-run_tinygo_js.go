//go:build tinygo && js

package cxshell

import (
	"context"
	"io"
)

// CommandNames returns nothing, as this build has no cxshell.
func CommandNames() []CommandName { return nil }

// Run fails with ExitCodeUnavailable. The interpreter calls os.SameFile, which
// TinyGo does not have on js (tinygo-org/tinygo#6651).
func Run(_ context.Context, _ ScriptText, options Options) int {
	if options.OptionsStderr != nil {
		if _, err := io.WriteString(options.OptionsStderr, "cxshell: not in the TinyGo js/wasm build of cx, TinyGo has no os.SameFile on js\n"); err != nil {
			return ExitCodeUnavailable
		}
	}
	return ExitCodeUnavailable
}
