// Package visor pkg/visor/hypervisor_handlers_health.go c3-vis-core
package visor

import (
	"errors"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// getServiceHealth returns the health of all configured deployment services, fetched
// through the visor so the UI sees what the visor sees.
func (hv *Hypervisor) getServiceHealth() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.visor == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, []visorapi.ServiceHealthEntry{})
			return
		}
		entries, err := hv.visor.ServiceHealth()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, entries)
	}
}

// getSvcFetch proxies FetchServiceData(service, path) for tpd, ut, sd, ar, rf or dmsgd.
// The body is returned as-is as application/octet-stream.
func (hv *Hypervisor) getSvcFetch() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.visor == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable,
				map[string]string{"error": "visor unavailable"})
			return
		}
		service := r.URL.Query().Get("service")
		path := r.URL.Query().Get("path")
		if service == "" || path == "" {
			httputil.WriteJSON(w, r, http.StatusBadRequest,
				map[string]string{"error": "service and path query params required"})
			return
		}
		// A fetch over dmsg can outlast the server's 10s WriteTimeout, so extend the write
		// deadline for this response. The /api 30s timeout still bounds the fetch.
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(httpTimeout + 5*time.Second)); err != nil {
			hv.log(r).WithError(err).Debug("getSvcFetch: could not extend the write deadline")
		}
		body, err := hv.visor.fetchServiceDataCtx(r.Context(), service, path)
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, ErrDmsgNotReady) {
				// No dmsg session yet is not a service failure, so answer 503 and let the client retry.
				status = http.StatusServiceUnavailable
			}
			httputil.WriteJSON(w, r, status, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		// G705 false positive: the body is served as application/octet-stream, not rendered.
		if _, err := w.Write(body); err != nil { //nolint:gosec // G705: octet-stream proxy payload, not an HTML sink
			hv.log(r).WithError(err).Warn("getSvcFetch: failed to write response body")
		}
	}
}

// provides summary of health information for every visor
func (hv *Hypervisor) getHealth() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		vh := &Health{}

		type healthRes struct {
			h   *visorapi.HealthInfo
			err error
		}

		resCh := make(chan healthRes)
		tCh := time.After(HealthTimeout)

		go func() {
			hi, err := ctx.API.Health()
			resCh <- healthRes{hi, err}
		}()

		select {
		case res := <-resCh:
			if res.err != nil {
				vh.Status = http.StatusInternalServerError
			} else {
				vh.HealthInfo = res.h
				vh.Status = http.StatusOK
			}

			httputil.WriteJSON(w, r, http.StatusOK, vh)
		case <-tCh:
			httputil.WriteJSON(w, r, http.StatusRequestTimeout, &Health{Status: http.StatusRequestTimeout})
		}
	})
}
