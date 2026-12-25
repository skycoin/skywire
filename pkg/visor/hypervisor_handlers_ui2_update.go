// Package visor pkg/visor/hypervisor_handlers_ui2_update.go c3-vis-core
package visor

import (
	"context"
	"net/http"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// hostUpdater updates the Skywire this hypervisor runs in.
type hostUpdater interface {
	Check(ctx context.Context) ui2.Update
	Install() error
}

// updaterFor returns the updater when the page shows the hypervisor's own
// visor, the only one it can update.
func (hv *Hypervisor) updaterFor(r *http.Request) hostUpdater {
	if hv.updater == nil || r.PathValue("pk") != hv.c.PK.Hex() {
		return nil
	}
	return hv.updater
}

// ui2Update serves the update box. A page that followed an update to its end
// is loaded again, because it came from the version before.
func (hv *Hypervisor) ui2Update() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, _ *httpCtx) {
		updater := hv.updaterFor(r)
		if updater == nil {
			http.NotFound(w, r)
			return
		}
		u := updater.Check(r.Context())
		u.PK = r.PathValue("pk")
		if r.URL.Query().Get("started") != "" && !u.Downloading && !u.Installing && u.Err == "" {
			w.Header().Set("HX-Refresh", "true")
		}
		hv.render(w, r, ui2.UpdateBox(u))
	})
}

// ui2UpdateInstall starts the update and shows it in the box.
func (hv *Hypervisor) ui2UpdateInstall() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, _ *httpCtx) {
		updater := hv.updaterFor(r)
		if updater == nil {
			http.NotFound(w, r)
			return
		}
		err := updater.Install()
		u := updater.Check(r.Context())
		u.PK = r.PathValue("pk")
		if err != nil {
			u.Err = err.Error()
		}
		hv.render(w, r, ui2.UpdateBox(u))
	})
}
