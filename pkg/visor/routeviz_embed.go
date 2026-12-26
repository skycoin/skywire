// Package visor pkg/visor/routeviz_embed.go c3-vis-core
package visor

import (
	_ "embed"
	"net/http"
)

// routeVizHTML is the /route-viz page, which polls /api/visors and route-mux
// (docs/design/route-visualizer.md).
//
//go:embed routeviz/routeviz.html
var routeVizHTML []byte

// getRouteViz serves the embedded route-visualizer page. Static, no auth of
// its own — the data it fetches (/api/...) carries the hypervisor's auth.
func (hv *Hypervisor) getRouteViz() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if _, err := w.Write(routeVizHTML); err != nil {
			hv.log(r).WithError(err).Debug("route-viz page write failed")
		}
	}
}
