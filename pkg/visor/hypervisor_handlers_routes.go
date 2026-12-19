// Package visor pkg/visor/hypervisor_handlers_routes.go c3-vis-core
package visor

import (
	"io"
	"net/http"
	"slices"
	"sort"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/usermanager"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func (hv *Hypervisor) getRoutes() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		qSummary, err := httputil.BoolFromQuery(r, "summary", false)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}

		rules, err := ctx.API.RoutingRules()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}

		resp := make([]visorapi.RoutingRuleResp, len(rules))
		for i, rule := range rules {
			resp[i] = makeRoutingRuleResp(rule.KeyRouteID(), rule, qSummary)
		}

		httputil.WriteJSON(w, r, http.StatusOK, resp)
	})
}

func (hv *Hypervisor) deleteRoute() http.HandlerFunc {
	return hv.withCtx(hv.routeCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		if err := ctx.API.RemoveRoutingRule(ctx.RtKey); err != nil {
			httputil.WriteJSON(w, r, http.StatusNotFound, err)
			return
		}

		httputil.WriteJSON(w, r, http.StatusOK, true)
	})
}

// getRouteMux surfaces live per-mux-leg route telemetry for one app's
// active route group(s) over HTTP — the browser-reachable seam behind the
// route visualizer (/route-viz). It wraps the visor's RouteGroupMuxInfo RPC,
// which until now was only reachable from `cli proxy mux info`.
//
//	GET /api/visors/{pk}/route-mux?app=<name>   (app defaults to skysocks-client)
//
// Each returned route group carries its descriptor plus a per-leg list with
// transport id/type, next-hop PK, smoothed latency, rg-scoped byte/packet
// counters, SACK retransmits, and the leg's alive/standby gate state — enough
// for the page to render the legs live and derive throughput from the byte
// deltas between polls.
func (hv *Hypervisor) getRouteMux() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		app := r.URL.Query().Get("app")
		if app == "" {
			app = "skysocks-client"
		}
		infos, err := ctx.API.RouteGroupMuxInfo(app)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		if infos == nil {
			infos = []visorapi.MuxRouteGroupInfo{}
		}
		httputil.WriteJSON(w, r, http.StatusOK, infos)
	})
}

// getRouteMuxApps lists the names the route-mux endpoint answers for the
// visor's active route groups: the app each was dialed with, such as
// skynet-client-8080 for a forward, and the name `rg ls` shows, port:N.
//
//	GET /api/visors/{pk}/route-mux/apps
func (hv *Hypervisor) getRouteMuxApps() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		routes, err := ctx.API.ActiveRoutes()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		names := []string{}
		add := func(name string) {
			if name != "" && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		for _, info := range ui2MuxRouteGroups(ctx) {
			add(info.AppName)
		}
		for _, rt := range routes {
			add(rt.AppName)
		}
		sort.Strings(names)
		httputil.WriteJSON(w, r, http.StatusOK, names)
	})
}

func (hv *Hypervisor) postMinHops() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var reqBody struct {
			MinHops uint16 `json:"min_hops"`
		}

		if err := httputil.ReadJSON(r, &reqBody); err != nil {
			if err != io.EOF {
				hv.log(r).Warnf("postMinHops request: %v", err)
			}
			httputil.WriteJSON(w, r, http.StatusBadRequest, usermanager.ErrMalformedRequest)
			return
		}

		if err := ctx.API.SetMinHops(reqBody.MinHops); err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, struct{}{})
	})
}
