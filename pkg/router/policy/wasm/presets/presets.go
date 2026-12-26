// Package presets pkg/router/policy/wasm/presets/presets.go c2-net-routing
//
// One embedded bundle.wasm carries all presets and dispatches by name. manifest.json lists
// the names, so add a preset in the bundle main.go, rebuild and list it.
package presets

import (
	_ "embed"
	"encoding/json"
	"slices"
)

//go:embed bundle.wasm
var bundleWASM []byte

//go:embed manifest.json
var manifestJSON []byte

var descriptions = loadManifest()

func loadManifest() map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal(manifestJSON, &m) //nolint:errcheck
	return m
}

// Bundle returns the embedded module. Select a preset with policywasm.WithPreset(name).
func Bundle() []byte { return bundleWASM }

// Has reports whether name is a known WASM preset (manifest membership).
func Has(name string) bool {
	_, ok := descriptions[name]
	return ok
}

// Describe returns the one-line manifest description for a preset name,
// if it exists.
func Describe(name string) (string, bool) {
	s, ok := descriptions[name]
	return s, ok
}

// Names returns the available WASM preset names, sorted.
func Names() []string {
	names := make([]string, 0, len(descriptions))
	for n := range descriptions {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
