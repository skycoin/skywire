// Package router pkg/router/settings_group.go c2-net-routing
//
// Per-group knob resolution for app overrides, redone only on tag or catalog change, never
// per packet.
package router

import (
	"time"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// knobs returns the group's resolved view. Nil-safe, and a nil view reads visor-wide
// values.
func (rg *RouteGroup) knobs() *routersettings.View {
	if rg == nil {
		return nil
	}
	return rg.knobHolder.View()
}

// refreshKnobs re-resolves the group's view if the catalog moved. Reports
// whether it did, so a service loop can reset its ticker on the same tick.
func (rg *RouteGroup) refreshKnobs() bool {
	if rg == nil {
		return false
	}
	return rg.knobHolder.Refresh()
}

// setKnobApp re-points the group (and its mux) at an app's overrides.
func (rg *RouteGroup) setKnobApp(app string) {
	if rg == nil || rg.knobHolder == nil {
		return
	}
	rg.knobHolder.SetApp(app)
}

// knobs returns the resolved knob view for the route group that owns this mux.
func (m *routeMux) knobs() *routersettings.View {
	if m == nil {
		return nil
	}
	return m.knobHolder.View()
}

// Each helper is one atomic load and an index, cheap enough for the send path.

// knRatio reads a KindRatio knob through this group's view.
func (rg *RouteGroup) knRatio(k *routersettings.Knob) float64 { return rg.knobs().Ratio(k) }

// knDur reads a KindDuration knob through this group's view.
func (rg *RouteGroup) knDur(k *routersettings.Knob) time.Duration { return rg.knobs().Duration(k) }

// knInt reads a KindCount knob through this group's view.
func (rg *RouteGroup) knInt(k *routersettings.Knob) int { return rg.knobs().Int(k) }

// knBool reads a KindBool knob through this group's view.
func (rg *RouteGroup) knBool(k *routersettings.Knob) bool { return rg.knobs().Bool(k) }

// knRatio reads a KindRatio knob through the owning group's view.
func (m *routeMux) knRatio(k *routersettings.Knob) float64 { return m.knobs().Ratio(k) }

// knDur reads a KindDuration knob through the owning group's view.
func (m *routeMux) knDur(k *routersettings.Knob) time.Duration { return m.knobs().Duration(k) }

// knInt reads a KindCount knob through the owning group's view.
func (m *routeMux) knInt(k *routersettings.Knob) int { return m.knobs().Int(k) }

// knBytes reads a KindBytes knob through the owning group's view.
func (m *routeMux) knBytes(k *routersettings.Knob) int64 { return m.knobs().Bytes(k) }
