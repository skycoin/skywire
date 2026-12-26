// Package logserver pkg/visor/logserver/uptime.go c3-vis-core
//
// The /uptime/* handlers, so a CLI can read session history without the unix socket RPC.
package logserver

import (
	"net/http"

	"github.com/skycoin/skywire/pkg/serviceuptime"
)

// SetUptimeRecorder sets the recorder. It may be called before or after routes are
// registered, since they nil-check per request.
func (api *API) SetUptimeRecorder(r *serviceuptime.Recorder) {
	api.uptimeRecorder = r
}

// registerUptimeRoutes mounts /uptime/* through route, which adds the
// auth check. Each handler answers 503 while api.uptimeRecorder is nil.
func (api *API) registerUptimeRoutes(route func(string, http.HandlerFunc)) {
	route("GET /uptime/now", func(w http.ResponseWriter, req *http.Request) {
		if api.uptimeRecorder == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serviceuptime.CurrentSessionHandler(api.uptimeRecorder).ServeHTTP(w, req)
	})
	route("GET /uptime/sessions", func(w http.ResponseWriter, req *http.Request) {
		if api.uptimeRecorder == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serviceuptime.SessionsHandler(api.uptimeRecorder.Store()).ServeHTTP(w, req)
	})
	route("GET /uptime/timeline", func(w http.ResponseWriter, req *http.Request) {
		if api.uptimeRecorder == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serviceuptime.TimelineHandler(api.uptimeRecorder.Store()).ServeHTTP(w, req)
	})
	route("GET /uptime/dates", func(w http.ResponseWriter, req *http.Request) {
		if api.uptimeRecorder == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serviceuptime.DatesHandler(api.uptimeRecorder.Store()).ServeHTTP(w, req)
	})
}
