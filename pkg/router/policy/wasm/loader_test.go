//go:build !tinygo

package wasm

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/skycoin/skywire/pkg/router/policy"
)

// findExampleWASM locates app-mux.wasm, preferring SKYWIRE_APPMUX_WASM (a fresh CI build),
// and returns "" if not found.
func findExampleWASM() string {
	if p := os.Getenv("SKYWIRE_APPMUX_WASM"); p != "" {
		if _, err := os.Stat(p); err == nil { //nolint
			return p
		}
	}
	_, here, _, _ := runtime.Caller(0)
	repoRoot := here
	for range 8 {
		repoRoot = filepath.Dir(repoRoot)
		candidate := filepath.Join(repoRoot, "docs", "examples", "routing-policies", "wasm", "app-mux", "app-mux.wasm")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func TestWasmEvaluator_DecidesByApp(t *testing.T) {
	wasmPath := findExampleWASM()
	if wasmPath == "" {
		t.Skip("app-mux.wasm not built; run `tinygo build -target=wasi -no-debug -opt=2 -o app-mux.wasm .` in docs/examples/routing-policies/wasm/app-mux/")
	}
	wasmBytes, err := os.ReadFile(wasmPath) //nolint:gosec
	if err != nil {
		t.Fatalf("read wasm: %v", err)
	}

	eval, err := NewEvaluator("app-mux.wasm", wasmBytes)
	if err != nil {
		t.Fatalf("NewEvaluator: %v", err)
	}
	defer eval.Close() //nolint:errcheck

	cases := []struct {
		app         string
		wantMux     int
		wantMinHops int
	}{
		{"vpn-client", 4, 2},
		{"skychat", 1, 0},
		{"skysocks-client", 0, 0},
	}
	for _, c := range cases {
		spec, err := eval.Decide(context.Background(),
			policy.RoutingContext{App: c.app},
			nil)
		if err != nil {
			t.Errorf("Decide(%s): %v", c.app, err)
			continue
		}
		if spec.Mux != c.wantMux {
			t.Errorf("Decide(%s): Mux=%d, want %d", c.app, spec.Mux, c.wantMux)
		}
		if spec.MinHops != c.wantMinHops {
			t.Errorf("Decide(%s): MinHops=%d, want %d", c.app, spec.MinHops, c.wantMinHops)
		}
	}
}

func TestWasmEvaluator_MissingDecideRouteErrors(t *testing.T) {
	// Invalid bytes exercise the parse-error path of NewEvaluator.
	_, err := NewEvaluator("invalid.wasm", []byte("not a wasm module"))
	if err == nil {
		t.Errorf("expected error for non-wasm bytes, got nil")
	}
}
