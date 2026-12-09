//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_angular.go c3-vis-core
// The Angular UI's old address. Bookmarks and the systray of older builds
// open /angular/#/<route>, which this forwards to the same ui2 page.
// Remove after the v1.3.118 release.
package visor

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// angularRedirectHTML sends the fragment, which never reaches the server, to
// /angular/route. Relative URLs keep a /vnet/<port>/ prefix intact.
const angularRedirectHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Skywire</title>` +
	`<script>location.replace('route?to='+encodeURIComponent(location.hash)+(/[?&]embed=1(&|$)/.test(location.search)?'&embed=1':''));</script>` +
	`</head><body><noscript><a href="../">Skywire</a></noscript></body></html>`

// angularPages are the Angular /nodes/<page> routes and their ui2 pages.
var angularPages = map[string]string{
	"list": "", "rewards": "rewards", "services-health": "services", "network": "network",
	"resources": "resources", "uptime": "uptime", "transports": "transports", "visualizer": "tp-viz/",
}

var (
	angularPKRE      = regexp.MustCompile(`^[0-9a-fA-F]{66}$`)
	angularSegmentRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// serveAngularRedirect answers /angular/ with angularRedirectHTML and
// /angular/route with a redirect to the ui2 page of the route in ?to=.
func serveAngularRedirect(w http.ResponseWriter, r *http.Request) {
	switch strings.TrimPrefix(r.URL.Path, "/angular") {
	case "":
		w.Header().Set("Location", "angular/")
		w.WriteHeader(http.StatusMovedPermanently)
	case "/", "/index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write([]byte(angularRedirectHTML)) //nolint:errcheck
	case "/route":
		to := angularRouteUI2(r.URL.Query().Get("to"))
		if r.URL.Query().Get("embed") == "1" {
			to += "?embed=1"
		}
		w.Header().Set("Location", "../"+to)
		w.WriteHeader(http.StatusSeeOther)
	default:
		http.NotFound(w, r)
	}
}

// angularRouteUI2 maps an Angular hash route such as #/nodes/<pk>/apps to
// the ui2 URL relative to the dashboard root. Unknown routes give "", the root.
func angularRouteUI2(hash string) string {
	route, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(hash, "#"), "/"), "?")
	var seg []string
	for _, s := range strings.Split(route, "/") {
		if !angularSegmentRE.MatchString(s) {
			break
		}
		seg = append(seg, s)
	}
	at := func(i int) string {
		if i < len(seg) {
			return seg[i]
		}
		return ""
	}
	switch at(0) {
	case "nodes":
		if angularPKRE.MatchString(at(1)) {
			if _, ok := ui2.TabOf(at(2)); ok {
				return ui2.VisorURL(at(1), at(2))
			}
			return ui2.VisorURL(at(1), "info")
		}
		if p, ok := angularPages[at(1)]; ok {
			return p
		}
	case "vpn":
		if angularPKRE.MatchString(at(1)) {
			return strings.Join(seg, "/")
		}
	case "vpnlogin":
		if angularPKRE.MatchString(at(1)) {
			return "vpn/" + at(1)
		}
	case "wallet":
		return "wallet/pages/"
	case "settings":
		return "settings"
	case "login":
		return "login"
	}
	return ""
}
