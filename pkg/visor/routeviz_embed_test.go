//go:build !mobile

package visor

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestGetRouteViz checks the page's content type and its wiring to /route-mux and the
// MuxLegInfo JSON tags.
func TestGetRouteViz(t *testing.T) {
	hv := &Hypervisor{}
	w := httptest.NewRecorder()
	hv.getRouteViz()(w, httptest.NewRequest(http.MethodGet, "/route-viz", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type=%q, want text/html", ct)
	}
	body := w.Body.String()
	for _, want := range []string{
		"/api/visors/",            // visor list fetch
		"/route-mux?app=",         // the live per-leg data endpoint
		"remote_pk", "latency_ms", // MuxLegInfo JSON contract the page renders
		"standby", "retransmits", // gate-state + loss signal
	} {
		if !strings.Contains(body, want) {
			t.Errorf("route-viz page missing %q", want)
		}
	}
}
