// Package visor pkg/visor/hypervisor_handlers_ptywhitelist.go c3-vis-core
//
// The pty whitelist as JSON for the Android app, the same list ui2's
// terminal tab and `skywire cli pty whitelist` edit.
package visor

import (
	"fmt"
	"net/http"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
)

// ptyWhitelistEditRequest adds or removes keys from pty.whitelist.
type ptyWhitelistEditRequest struct {
	// Op is "add" or "rm".
	Op  string          `json:"op"`
	PKs []cipher.PubKey `json:"pks"`
}

func (hv *Hypervisor) ptyWhitelistRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/pty-whitelist", hv.getPtyWhitelist())
	r.Post("/visors/{pk}/pty-whitelist", hv.postPtyWhitelist())
}

// getPtyWhitelist answers every key allowed to use the pty, with the reason
// and whether it can be removed.
func (hv *Hypervisor) getPtyWhitelist() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		wl, err := ctx.API.PtyWhitelist()
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, wl)
	})
}

// postPtyWhitelist adds or removes keys and answers the whole list. Removing
// an implicit key is refused with the reason it is allowed.
func (hv *Hypervisor) postPtyWhitelist() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var req ptyWhitelistEditRequest
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, fmt.Errorf("malformed whitelist edit: %w", err))
			return
		}
		if req.Op != "add" && req.Op != "rm" {
			httputil.WriteJSON(w, r, http.StatusBadRequest, fmt.Errorf("op %q: want add or rm", req.Op))
			return
		}
		wl, err := ctx.API.PtyWhitelistEdit(req.Op, req.PKs)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, wl)
	})
}
