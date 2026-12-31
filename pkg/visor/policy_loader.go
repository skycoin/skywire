// Package visor pkg/visor/policy_loader.go c3-vis-core
// Loads routing policy backends. Every policy setting accepts .star and .wasm, and both give
// the same policy.Engine.
package visor

import (
	"path/filepath"
	"strings"

	"github.com/skycoin/skywire/pkg/router/policy"
	policywasm "github.com/skycoin/skywire/pkg/router/policy/wasm"
	wasmpresets "github.com/skycoin/skywire/pkg/router/policy/wasm/presets"
)

// policyEngine is a loaded policy's engine, its hot reload Watch (may be a no-op) and its
// close-stack tag.
type policyEngine struct {
	engine policy.Engine
	watch  func(logger func(string, ...any)) error
	tag    string // "router.policy" or "router.policy.wasm"
}

// loadPolicyEngine loads a Starlark or WASM policy by file extension. It returns nil, nil
// for empty or none.
func loadPolicyEngine(raw string, provider policy.Provider, logger func(string, ...any)) (*policyEngine, error) {
	if raw == "" || raw == "none" {
		return nil, nil
	}
	// preset:<name> uses an embedded WASM preset if one matches, else the Starlark loader.
	if name, ok := strings.CutPrefix(raw, "preset:"); ok {
		if wasmpresets.Has(name) {
			l, err := policywasm.NewLoaderBytes(name, wasmpresets.Bundle(),
				policywasm.WithPreset(name),
				policywasm.WithLogger(logger),
				policywasm.WithProvider(provider))
			if err != nil {
				return nil, err
			}
			return &policyEngine{engine: l, watch: l.Watch, tag: "router.policy.wasm"}, nil
		}
	}
	if isWasmPath(raw) {
		l, err := policywasm.NewLoader(raw,
			policywasm.WithLogger(logger),
			policywasm.WithProvider(provider))
		if err != nil {
			return nil, err
		}
		return &policyEngine{engine: l, watch: l.Watch, tag: "router.policy.wasm"}, nil
	}
	l, err := policy.NewLoader(raw,
		policy.WithLogger(logger),
		policy.WithProvider(provider))
	if err != nil {
		return nil, err
	}
	return &policyEngine{engine: l, watch: l.Watch, tag: "router.policy"}, nil
}

// loadAppPolicyEngine is loadPolicyEngine for one app, where "none" gives an engine that does
// nothing. A nil engine would leave the app on the visor-wide policy.
func loadAppPolicyEngine(raw string, provider policy.Provider, logger func(string, ...any)) (*policyEngine, error) {
	if raw != "none" {
		return loadPolicyEngine(raw, provider, logger)
	}
	l, err := policy.NewLoader(raw)
	if err != nil {
		return nil, err
	}
	return &policyEngine{engine: l, watch: l.Watch, tag: "router.policy"}, nil
}

// isWasmPath reports whether raw names a .wasm file. Inline values (no "@") are Starlark.
func isWasmPath(raw string) bool {
	if !strings.HasPrefix(raw, "@") {
		return false
	}
	return strings.EqualFold(filepath.Ext(strings.TrimPrefix(raw, "@")), ".wasm")
}
