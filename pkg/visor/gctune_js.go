//go:build js && wasm

// Package visor pkg/visor/gctune_js.go c3-vis-core
package visor

import (
	"os"
	"runtime/debug"

	"github.com/skycoin/skywire/pkg/logging"
)

// wasmDefaultGCPercent is the default GOGC in a browser. Wasm memory never shrinks, so the
// peak heap is permanent. GOMEMLIMIT is avoided as it can make the GC run nonstop.
const wasmDefaultGCPercent = 50

// applyGCTuning sets the wasm GOGC default unless GOGC is set. It reads the variable so
// that an explicit GOGC=100 is honored.
func applyGCTuning(log *logging.Logger) {
	if os.Getenv("GOGC") != "" {
		return
	}
	prev := debug.SetGCPercent(wasmDefaultGCPercent)
	log.Infof("GOGC set to %d for wasm (was %d): linear memory is never returned to the host, so heap PEAK is permanent",
		wasmDefaultGCPercent, prev)
}
