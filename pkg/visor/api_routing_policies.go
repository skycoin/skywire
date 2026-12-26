// Package visor pkg/visor/api_routing_policies.go c3-vis-core
//
// Read-only view of the router's default and per-app routing policies for the HV UI.
package visor

import (
	"path/filepath"
	"strings"

	"github.com/skycoin/skywire/pkg/router/policy"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// RoutingPolicies summarizes the installed DialHook, empty if there is none or it is not a
// *policy.Hook.
func (v *Visor) RoutingPolicies() (*visorapi.RoutingPoliciesSummary, error) {
	out := &visorapi.RoutingPoliciesSummary{PerApp: map[string]*visorapi.RoutingPolicyInfo{}}
	if v.router == nil {
		return out, nil
	}
	hook, ok := v.router.DialHook().(*policy.Hook)
	if !ok || hook == nil {
		return out, nil
	}
	snap := hook.Snapshot()
	if snap.Default != nil {
		out.Default = &visorapi.RoutingPolicyInfo{
			Source:  snap.Default.Source,
			Active:  snap.Default.Active,
			Backend: backendFromSource(snap.Default.Source),
		}
	}
	for name, eng := range snap.PerApp {
		out.PerApp[name] = &visorapi.RoutingPolicyInfo{
			Source:  eng.Source,
			Active:  eng.Active,
			Backend: backendFromSource(eng.Source),
		}
	}
	return out, nil
}

// backendFromSource derives "skylark", "wasm" or "" from the engine's Source.
func backendFromSource(source string) string {
	if source == "" || source == "<noop>" || source == "<inline>" {
		return ""
	}
	if strings.EqualFold(filepath.Ext(source), ".wasm") {
		return "wasm"
	}
	return "skylark"
}
