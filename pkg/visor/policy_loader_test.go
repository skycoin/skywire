//go:build !tinygo

package visor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/policy"
)

// findRepoArtifact walks up from the test's runtime directory
// looking for path. Returns "" when not found.
func findRepoArtifact(t *testing.T, path ...string) string {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	dir := here
	for range 8 {
		dir = filepath.Dir(dir)
		parts := append([]string{dir}, path...)
		candidate := filepath.Join(parts...)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func TestLoadPolicyEngine_DispatchesByExtension(t *testing.T) {
	wasmPath := findRepoArtifact(t, "docs", "examples", "routing-policies",
		"wasm", "app-mux", "app-mux.wasm")
	if wasmPath == "" {
		t.Skip("app-mux.wasm not built; see docs/examples/routing-policies/wasm/")
	}

	// .wasm path → WASM backend (tag carries the backend name).
	pe, err := loadPolicyEngine("@"+wasmPath, nil, nil)
	if err != nil {
		t.Fatalf("loadPolicyEngine(wasm): %v", err)
	}
	defer pe.engine.Close() //nolint:errcheck
	if pe.tag != "router.policy.wasm" {
		t.Errorf("wasm path picked tag %q, want router.policy.wasm", pe.tag)
	}

	// Empty / "none" → nil engine, no error.
	for _, raw := range []string{"", "none"} {
		got, err := loadPolicyEngine(raw, nil, nil)
		if err != nil {
			t.Errorf("loadPolicyEngine(%q): err=%v, want nil", raw, err)
		}
		if got != nil {
			t.Errorf("loadPolicyEngine(%q): engine=%v, want nil", raw, got)
		}
	}
}

func TestLoadPolicyEngine_DecidesViaWASM(t *testing.T) {
	wasmPath := findRepoArtifact(t, "docs", "examples", "routing-policies",
		"wasm", "app-mux", "app-mux.wasm")
	if wasmPath == "" {
		t.Skip("app-mux.wasm not built")
	}
	pe, err := loadPolicyEngine("@"+wasmPath, nil, nil)
	if err != nil {
		t.Fatalf("loadPolicyEngine: %v", err)
	}
	defer pe.engine.Close() //nolint:errcheck

	// Goes through the visor helper, which production code uses.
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
		spec, err := pe.engine.Decide(context.Background(),
			policy.RoutingContext{App: c.app}, nil)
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

func TestHookRegisterApp_ReturnsPrevForRuntimeSwap(t *testing.T) {
	wasmPath := findRepoArtifact(t, "docs", "examples", "routing-policies",
		"wasm", "app-mux", "app-mux.wasm")
	if wasmPath == "" {
		t.Skip("app-mux.wasm not built")
	}

	pe1, err := loadPolicyEngine("@"+wasmPath, nil, nil)
	if err != nil {
		t.Fatalf("load #1: %v", err)
	}
	pe2, err := loadPolicyEngine("@"+wasmPath, nil, nil)
	if err != nil {
		t.Fatalf("load #2: %v", err)
	}
	defer pe2.engine.Close() //nolint:errcheck

	hook := policy.NewHook(nil)

	// First registration returns nil (no prior engine).
	if prev := hook.RegisterApp("vpn-client", pe1.engine); prev != nil {
		t.Errorf("first RegisterApp returned non-nil prev: %v", prev)
	}
	// Registering again returns the first engine for the caller to Close, which
	// SetAppRoutingPolicy's swap relies on.
	prev := hook.RegisterApp("vpn-client", pe2.engine)
	if prev == nil {
		t.Fatalf("second RegisterApp returned nil prev, want pe1.engine")
	}
	if prev != pe1.engine {
		t.Errorf("RegisterApp returned wrong prev engine")
	}
	if err := prev.Close(); err != nil {
		t.Errorf("Close prev: %v", err)
	}

	// Nil engine clears the registration; returns the current.
	prev2 := hook.RegisterApp("vpn-client", nil)
	if prev2 != pe2.engine {
		t.Errorf("RegisterApp(nil) returned wrong prev engine")
	}
}

// TestAppPolicyNoneOverridesTheVisorWidePolicy checks that an app set to none runs without a
// policy, and that an empty policy goes back to the visor-wide one.
func TestAppPolicyNoneOverridesTheVisorWidePolicy(t *testing.T) {
	visorWide, err := loadPolicyEngine("preset:adaptive", nil, nil)
	require.NoError(t, err)
	hook := policy.NewHook(visorWide.engine)
	routes := func() int {
		adj, err := hook.BeforeDial(t.Context(), router.DialInfo{AppName: "skysocks-client"})
		require.NoError(t, err)
		return adj.MuxRoutes
	}
	require.NotEmpty(t, routes(), "the visor-wide policy sets the route count")

	none, err := loadAppPolicyEngine("none", nil, nil)
	require.NoError(t, err)
	require.NotNil(t, none)
	hook.RegisterApp("skysocks-client", none.engine)
	require.Empty(t, routes(), "none runs without a policy")

	empty, err := loadAppPolicyEngine("", nil, nil)
	require.NoError(t, err)
	require.Nil(t, empty)
	hook.RegisterApp("skysocks-client", nil)
	require.NotEmpty(t, routes(), "empty goes back to the visor-wide policy")
}
