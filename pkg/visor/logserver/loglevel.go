// Package logserver pkg/visor/logserver/loglevel.go c3-vis-core
package logserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
)

// DefaultTempLogLevelTTL is how long POST /debug/loglevel holds a level when
// the request names no ttl.
const DefaultTempLogLevelTTL = 15 * time.Minute

// LogLevelStatus is what /debug/loglevel reports. Base and Until are set only during a
// temporary level, which goes back to Base at Until.
type LogLevelStatus struct {
	Level string     `json:"level"`
	Base  string     `json:"base,omitempty"`
	Until *time.Time `json:"until,omitempty"`
}

// LogLevelController changes the visor's log level for a bounded time. A
// temporary level is never written to the config, so a restart ends it too.
type LogLevelController interface {
	LogLevelStatus() LogLevelStatus
	SetTempLogLevel(level logging.Level, ttl time.Duration) (LogLevelStatus, error)
	ClearTempLogLevel() LogLevelStatus
}

// SetLogLevelController enables /debug/loglevel. Until it is called the
// routes answer 503.
func (api *API) SetLogLevelController(c LogLevelController) {
	api.logLevelController = c
}

// registerLogLevelRoutes mounts /debug/loglevel, so a survey-whitelisted key can GET, POST
// (level, ttl) or DELETE a temporary log level on one visor.
func (api *API) registerLogLevelRoutes(route func(string, http.HandlerFunc)) {
	route("GET /debug/loglevel", func(w http.ResponseWriter, req *http.Request) {
		if api.logLevelController == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeLogLevelStatus(w, req, api.logLevelController.LogLevelStatus())
	})
	route("POST /debug/loglevel", func(w http.ResponseWriter, req *http.Request) {
		if api.logLevelController == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		q := req.URL.Query()
		level, err := logging.LevelFromString(q.Get("level"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ttl := DefaultTempLogLevelTTL
		if s := q.Get("ttl"); s != "" {
			if ttl, err = time.ParseDuration(s); err != nil {
				http.Error(w, fmt.Sprintf("invalid ttl %q: %v", s, err), http.StatusBadRequest)
				return
			}
		}
		st, err := api.logLevelController.SetTempLogLevel(level, ttl)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeLogLevelStatus(w, req, st)
	})
	route("DELETE /debug/loglevel", func(w http.ResponseWriter, req *http.Request) {
		if api.logLevelController == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeLogLevelStatus(w, req, api.logLevelController.ClearTempLogLevel())
	})
}

func writeLogLevelStatus(w http.ResponseWriter, req *http.Request, st LogLevelStatus) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(st); err != nil {
		httputil.GetLogger(req).WithError(err).Error("failed to write log level status")
	}
}
