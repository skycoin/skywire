//go:build !(js && wasm)

// Package visor pkg/visor/gctune_native.go c3-vis-core
package visor

import "github.com/skycoin/skywire/pkg/logging"

// applyGCTuning does nothing off wasm, since the OS reclaims a transient heap peak.
// See gctune_js.go.
func applyGCTuning(*logging.Logger) {}
