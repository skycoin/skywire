// Package logserver pkg/visor/logserver/stats.go c3-vis-core
// /stats/* endpoints for the local telemetry store. The survey whitelist only bounds DoS
// from range queries, since the CXO feed publishes the same data openly.
package logserver

import (
	"cmp"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/visor/stats"
)

// StatsReader is the read-only view of the telemetry store, met by *stats.Store.
type StatsReader interface {
	AllTransportRecords() ([]*stats.TransportRecord, error)
	GetTransportRecord(id uuid.UUID) (*stats.TransportRecord, error)
	TierNames() ([]string, error)
	TierBitmap(tier string, date time.Time) ([]byte, error)
	TierDates(tier string) ([]string, error)
	ServiceNames() ([]string, error)
	ServiceBitmap(svc string, date time.Time) ([]byte, error)
	ServiceDates(svc string) ([]string, error)
}

// SetStatsReader wires the telemetry store into the log server. Safe
// to call with nil — handlers degrade to "stats unavailable" 503.
func (api *API) SetStatsReader(r StatsReader) {
	api.statsReader = r
}

// statsTransportSnapshot is the /stats/transports response. It omits Daily, which would
// bloat the live view and is on /stats/transports/history.
type statsTransportSnapshot struct {
	ID        uuid.UUID           `json:"id"`
	Edges     []string            `json:"edges"`
	Type      string              `json:"type"`
	Label     string              `json:"label,omitempty"`
	FirstSeen time.Time           `json:"first_seen"`
	LastSeen  time.Time           `json:"last_seen"`
	Current   *stats.LiveSnapshot `json:"current,omitempty"`
}

// statsTransportHistory is the /stats/transports/history response, with daily rollups for
// the requested range.
type statsTransportHistory struct {
	ID        uuid.UUID           `json:"id"`
	Edges     []string            `json:"edges"`
	Type      string              `json:"type"`
	Label     string              `json:"label,omitempty"`
	FirstSeen time.Time           `json:"first_seen"`
	LastSeen  time.Time           `json:"last_seen"`
	Daily     []stats.DailyRollup `json:"daily,omitempty"`
}

// statsBitmapView maps a date to a 288-char bitmap. A missing date means no data, not
// necessarily offline.
type statsBitmapView map[string]string

// registerStatsRoutes mounts /stats/* through route, which adds the auth check.
func (api *API) registerStatsRoutes(route func(string, http.HandlerFunc)) {
	route("GET /stats/transports", api.handleStatsTransports)
	route("GET /stats/transports/history", api.handleStatsTransportsHistory)
	route("GET /stats/uptime", api.handleStatsUptime)
	route("GET /stats/services", api.handleStatsServices)
}

func (api *API) handleStatsTransports(w http.ResponseWriter, _ *http.Request) {
	if api.statsReader == nil {
		writeJSON(w, http.StatusServiceUnavailable, jsonObj{"error": "stats store not available"})
		return
	}
	records, err := api.statsReader.AllTransportRecords()
	if err != nil {
		api.logger.WithError(err).Warn("Stats: enumerate transports failed")
		writeJSON(w, http.StatusInternalServerError, jsonObj{"error": err.Error()})
		return
	}
	out := make([]statsTransportSnapshot, 0, len(records))
	for _, rec := range records {
		out = append(out, statsTransportSnapshot{
			ID:        rec.ID,
			Edges:     edgeStrings(rec),
			Type:      rec.Type,
			Label:     rec.Label,
			FirstSeen: rec.FirstSeen,
			LastSeen:  rec.LastSeen,
			Current:   rec.Current,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (api *API) handleStatsTransportsHistory(w http.ResponseWriter, req *http.Request) {
	if api.statsReader == nil {
		writeJSON(w, http.StatusServiceUnavailable, jsonObj{"error": "stats store not available"})
		return
	}
	since, until, err := parseTimeRange(req, defaultHistoryWindow)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, jsonObj{"error": err.Error()})
		return
	}

	// Optional id= filter: if set, only return that transport's row.
	if idParam := req.URL.Query().Get("id"); idParam != "" {
		id, err := uuid.Parse(idParam)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, jsonObj{"error": "invalid id (must be UUID)"})
			return
		}
		rec, err := api.statsReader.GetTransportRecord(id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, jsonObj{"error": err.Error()})
			return
		}
		if rec == nil {
			writeJSON(w, http.StatusOK, []statsTransportHistory{})
			return
		}
		writeJSON(w, http.StatusOK, []statsTransportHistory{historyFromRecord(rec, since, until)})
		return
	}

	records, err := api.statsReader.AllTransportRecords()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, jsonObj{"error": err.Error()})
		return
	}
	out := make([]statsTransportHistory, 0, len(records))
	for _, rec := range records {
		h := historyFromRecord(rec, since, until)
		if len(h.Daily) == 0 {
			continue
		}
		out = append(out, h)
	}
	writeJSON(w, http.StatusOK, out)
}

func (api *API) handleStatsUptime(w http.ResponseWriter, req *http.Request) {
	if api.statsReader == nil {
		writeJSON(w, http.StatusServiceUnavailable, jsonObj{"error": "stats store not available"})
		return
	}
	api.handleBitmapEndpoint(w, req, api.statsReader.TierNames, api.statsReader.TierDates, api.statsReader.TierBitmap)
}

func (api *API) handleStatsServices(w http.ResponseWriter, req *http.Request) {
	if api.statsReader == nil {
		writeJSON(w, http.StatusServiceUnavailable, jsonObj{"error": "stats store not available"})
		return
	}
	api.handleBitmapEndpoint(w, req, api.statsReader.ServiceNames, api.statsReader.ServiceDates, api.statsReader.ServiceBitmap)
}

// handleBitmapEndpoint is the shared body of /stats/uptime and /stats/services. It returns
// {name: {date: bitmap}} for the requested window.
func (api *API) handleBitmapEndpoint(
	w http.ResponseWriter, req *http.Request,
	listNames func() ([]string, error),
	listDates func(string) ([]string, error),
	getBitmap func(string, time.Time) ([]byte, error),
) {
	if api.statsReader == nil {
		writeJSON(w, http.StatusServiceUnavailable, jsonObj{"error": "stats store not available"})
		return
	}
	since, until, err := parseTimeRange(req, defaultHistoryWindow)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, jsonObj{"error": err.Error()})
		return
	}

	names, err := listNames()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, jsonObj{"error": err.Error()})
		return
	}

	sinceKey := since.UTC().Format("2006-01-02")
	untilKey := until.UTC().Format("2006-01-02")

	out := make(map[string]statsBitmapView, len(names))
	for _, name := range names {
		dates, err := listDates(name)
		if err != nil {
			api.logger.WithError(err).WithField("name", name).Warn("Stats: list dates failed")
			continue
		}
		view := statsBitmapView{}
		for _, date := range dates {
			if date < sinceKey || date > untilKey {
				continue
			}
			d, err := time.Parse("2006-01-02", date)
			if err != nil {
				continue
			}
			bm, err := getBitmap(name, d)
			if err != nil {
				continue
			}
			view[date] = stats.Render(bm)
		}
		if len(view) > 0 {
			out[name] = view
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// defaultHistoryWindow is the default since, seven days like the CXO publisher's window.
const defaultHistoryWindow = 7 * 24 * time.Hour

// parseTimeRange reads since and until (RFC3339), defaulting to now minus the window and
// now, and checks their order.
func parseTimeRange(req *http.Request, defaultWindow time.Duration) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	since := now.Add(-defaultWindow)
	until := now

	if s := req.URL.Query().Get("since"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return time.Time{}, time.Time{}, errBadTime("since", err)
		}
		since = t.UTC()
	}
	if u := req.URL.Query().Get("until"); u != "" {
		t, err := time.Parse(time.RFC3339, u)
		if err != nil {
			return time.Time{}, time.Time{}, errBadTime("until", err)
		}
		until = t.UTC()
	}
	if until.Before(since) {
		return time.Time{}, time.Time{}, &timeRangeError{msg: "until must be ≥ since"}
	}
	return since, until, nil
}

type timeRangeError struct{ msg string }

func (e *timeRangeError) Error() string { return e.msg }

func errBadTime(field string, cause error) error {
	return &timeRangeError{msg: field + ": " + cause.Error() + " (expected RFC3339)"}
}

// historyFromRecord builds a statsTransportHistory with Daily sliced to the window. Daily is
// kept sorted by UTC date (YYYY-MM-DD).
func historyFromRecord(rec *stats.TransportRecord, since, until time.Time) statsTransportHistory {
	sinceKey := since.UTC().Format("2006-01-02")
	untilKey := until.UTC().Format("2006-01-02")
	out := statsTransportHistory{
		ID:        rec.ID,
		Edges:     edgeStrings(rec),
		Type:      rec.Type,
		Label:     rec.Label,
		FirstSeen: rec.FirstSeen,
		LastSeen:  rec.LastSeen,
	}
	for _, d := range rec.Daily {
		if d.Date < sinceKey || d.Date > untilKey {
			continue
		}
		out.Daily = append(out.Daily, d)
	}
	// Daily is already in append order (oldest → newest) but sort
	// defensively so consumers can rely on the contract.
	slices.SortFunc(out.Daily, func(a, b stats.DailyRollup) int {
		return cmp.Compare(a.Date, b.Date)
	})
	return out
}

// edgeStrings hex-encodes the two pubkeys on a transport record for
// JSON output. Returns a freshly allocated slice each call.
func edgeStrings(rec *stats.TransportRecord) []string {
	out := make([]string, 0, len(rec.Edges))
	for _, pk := range rec.Edges {
		out = append(out, pk.String())
	}
	return out
}
