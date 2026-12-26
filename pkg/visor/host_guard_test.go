package visor

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestHostGuard(t *testing.T) {
	hv := &Hypervisor{c: visorconfig.HypervisorConfig{HTTPAddr: "hv.example.net:8000", AllowedHosts: []string{"Panel.example.org"}}}
	h := hv.hostGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	for host, want := range map[string]int{
		"127.0.0.1:8000": 200, "localhost:8000": 200, "[::1]:8000": 200, "::1": 200, "192.168.0.2:8000": 200,
		"mainframe:8000": 200, "mainframe.local:8000": 200, "mesh.localhost": 200, "": 200,
		"0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c.skynet": 200, "home.dmsg:8000": 200,
		"hv.example.net": 200, "panel.example.org:443": 200, "panel.example.org.": 200,
		"site.example:8000": 403, "local.site.example": 403, "127.0.0.1.site.example": 403, "xlocal.example": 403,
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("host %q: got %d, want %d", host, rec.Code, want)
		}
	}
}
