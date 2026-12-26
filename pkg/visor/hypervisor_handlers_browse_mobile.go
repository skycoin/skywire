//go:build mobile

// Package visor pkg/visor/hypervisor_handlers_browse_mobile.go c3-vis-core
// The mobile build has no mesh browser or manager UI. /api/* is unchanged and "/" serves
// a one-line page for health checks.
package visor

import "net/http"

const mobileIndexHTML = `<!doctype html><html><head><title>skywire-mobile</title></head>` +
	`<body>skywire-mobile core &mdash; API-only build. The manager UI is not included; ` +
	`the visor&#39;s authenticated local API is served under /api/.</body></html>`

// uiHandler replaces the embedded manager UI: "/" identifies the build; every
// other non-API path 404s (the API routes are matched before this catch-all).
func (hv *Hypervisor) uiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write([]byte(mobileIndexHTML)) //nolint:errcheck
			return
		}
		http.NotFound(w, r)
	})
}

// getUIVersion answers an empty fingerprint: there is no embedded UI to version.
func (hv *Hypervisor) getUIVersion() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
	}
}

// logUIRoot is a no-op on mobile: the phone serves no desk and no dashboard
// root, so there is nothing to explain about the UI root.
func (hv *Hypervisor) logUIRoot() {}

// execModule reports no command module, since mobile embeds none. This keeps Serve() from
// starting the desk listener.
func (hv *Hypervisor) execModule() (path string, ok bool) { return "", false }

// deskRootHandler returns h unchanged. It only keeps the call site compiling on mobile.
func deskRootHandler(h http.Handler) http.Handler { return h }
