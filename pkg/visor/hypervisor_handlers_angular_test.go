//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_angular_test.go c3-vis-core
package visor

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAngularRedirect forwards the Angular UI's hash routes to ui2.
func TestAngularRedirect(t *testing.T) {
	pk := strings.Repeat("ab", 33)
	for from, to := range map[string]string{
		"#/nodes/" + pk + "/apps":           "../visors/" + pk + "/apps",
		"#/nodes/" + pk + "/transports/2":   "../visors/" + pk + "/transports",
		"#/nodes/" + pk:                     "../visors/" + pk + "/info",
		"#/nodes/" + pk + "/nosuchtab":      "../visors/" + pk + "/info",
		"#/nodes/list":                      "../",
		"#/nodes/list/1":                    "../",
		"#/nodes/rewards":                   "../rewards",
		"#/nodes/services-health":           "../services",
		"#/vpn/" + pk + "/status":           "../vpn/" + pk + "/status",
		"#/vpn/" + pk + "/servers/public/1": "../vpn/" + pk + "/servers/public/1",
		"#/vpnlogin/" + pk:                  "../vpn/" + pk,
		"#/wallet":                          "../wallet/pages/",
		"#/settings":                        "../settings",
		"#/login":                           "../login",
		"#/nodes/" + pk + "/apps?x=1":       "../visors/" + pk + "/apps",
		"#/vpn/" + pk + "/../../x":          "../vpn/" + pk,
		"#/vpn/nope":                        "../",
		"#//evil.example":                   "../",
		"":                                  "../",
		"#/no/such/route":                   "../",
	} {
		w := httptest.NewRecorder()
		serveAngularRedirect(w, httptest.NewRequest(http.MethodGet, "/angular/route?to="+url.QueryEscape(from), nil))
		require.Equal(t, http.StatusSeeOther, w.Code, from)
		require.Equal(t, to, w.Header().Get("Location"), from)
	}

	w := httptest.NewRecorder()
	serveAngularRedirect(w, httptest.NewRequest(http.MethodGet, "/angular/route?embed=1&to="+url.QueryEscape("#/nodes/"+pk+"/chat"), nil))
	require.Equal(t, "../visors/"+pk+"/chat?embed=1", w.Header().Get("Location"))
	w = httptest.NewRecorder()
	serveAngularRedirect(w, httptest.NewRequest(http.MethodGet, "/angular/route?embed=1&to=", nil))
	require.Equal(t, "../?embed=1", w.Header().Get("Location"))

	for _, p := range []string{"/angular/", "/angular/index.html"} {
		w := httptest.NewRecorder()
		serveAngularRedirect(w, httptest.NewRequest(http.MethodGet, p, nil))
		require.Equal(t, http.StatusOK, w.Code, p)
		require.Contains(t, w.Body.String(), "location.replace('route?to='+encodeURIComponent(location.hash)", p)
		require.Contains(t, w.Body.String(), "'&embed=1'", p)
	}
	w = httptest.NewRecorder()
	serveAngularRedirect(w, httptest.NewRequest(http.MethodGet, "/angular/main.js", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}
