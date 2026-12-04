// Package visor pkg/visor/hypervisor_handlers_ui2_terminal.go c3-vis-core
package visor

// The terminal tab hosts the existing dmsgpty page and the pty whitelist.

import (
	"net/http"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func (hv *Hypervisor) ui2TerminalRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/terminal", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		wl, err := ctx.API.PtyWhitelist()
		hv.render(w, r, ui2.TerminalPage(r.PathValue("pk"), ui2PtyWhitelistOf(r.PathValue("pk"), wl, err)))
	}))
	r.Post("/visors/{pk}/pty-whitelist/{op}", hv.ui2PtyWhitelistEdit())
}

func ui2PtyWhitelistOf(pk string, wl *visorapi.PtyWhitelist, err error) ui2.PtyWhitelist {
	out := ui2.PtyWhitelist{PK: pk}
	if err != nil {
		out.Err = err.Error()
	}
	if wl != nil {
		out.Entries = wl.Entries
		out.Empty = len(wl.Whitelist) == 0
	}
	return out
}

// ui2PtyWhitelistEdit adds or removes the one key in the form field pk and
// answers with the whole section.
func (hv *Hypervisor) ui2PtyWhitelistEdit() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		op := r.PathValue("op")
		if op != "add" && op != "rm" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		var pk cipher.PubKey
		err := pk.Set(r.PostForm.Get("pk"))
		if err == nil {
			_, err = ctx.API.PtyWhitelistEdit(op, []cipher.PubKey{pk})
		}
		wl, lerr := ctx.API.PtyWhitelist()
		sec := ui2PtyWhitelistOf(r.PathValue("pk"), wl, lerr)
		if err != nil {
			hv.render(w, r, ui2.PtyWhitelistSection(sec), ui2.Toast(hv.ui2ErrorText(r, err), true))
			return
		}
		toast := hv.ui2T(r, "pty-whitelist.added")
		if op == "rm" {
			toast = hv.ui2T(r, "pty-whitelist.removed")
		}
		hv.render(w, r, ui2.PtyWhitelistSection(sec), ui2.Toast(toast, false))
	})
}
