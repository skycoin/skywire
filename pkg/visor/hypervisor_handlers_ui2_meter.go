// Package visor pkg/visor/hypervisor_handlers_ui2_meter.go c3-vis-core
package visor

import (
	"net/http"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// The data-saving part of the settings tab, as `skywire cli visor network set --metered-mode`.

func (hv *Hypervisor) ui2MeterRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/settings/meter", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		hv.render(w, r, ui2.MeterPanel(hv.ui2MeterOf(r, ctx.API)))
	}))
	r.Put("/visors/{pk}/settings/meter", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
		mode := visorapi.ModeNormal
		if r.PostFormValue("saving") != "" {
			mode = visorapi.ModeLean
		}
		if err := ctx.API.NetworkSet(visorapi.NetworkSettings{MeteredMode: &mode}); err != nil {
			hv.render(w, r, ui2.MeterPanel(hv.ui2MeterOf(r, ctx.API)), ui2.Toast(hv.ui2ErrorText(r, err), true))
			return
		}
		hv.render(w, r, ui2.MeterPanel(hv.ui2MeterOf(r, ctx.API)), ui2.Toast(hv.ui2T(r, "meter.saved"), false))
	}))
}

func (hv *Hypervisor) ui2MeterOf(r *http.Request, api visorapi.API) ui2.Meter {
	m := ui2.Meter{PK: r.PathValue("pk")}
	snap, err := api.StateSnapshotProjected([]string{visorapi.SelectNetwork})
	switch {
	case err != nil:
		m.Err = hv.ui2ErrorText(r, err)
	case snap == nil || snap.Network == nil:
		m.Unavailable = true
	default:
		m.Metered = snap.Network.Metered
		m.Saving = snap.Network.MeteredMode != visorapi.ModeNormal
	}
	return m
}
