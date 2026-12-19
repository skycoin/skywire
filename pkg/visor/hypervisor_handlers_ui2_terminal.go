// Package visor pkg/visor/hypervisor_handlers_ui2_terminal.go c3-vis-core
package visor

// The terminal tab hosts the existing dmsgpty page, the pty whitelist and the
// saved pty fs mounts.

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func (hv *Hypervisor) ui2TerminalRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/terminal", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		wl, err := ctx.API.PtyWhitelist()
		hv.render(w, r, ui2.TerminalPage(r.PathValue("pk"), ui2PtyWhitelistOf(r.PathValue("pk"), wl, err),
			ui2PtyFsMountsOf(r.PathValue("pk"), ctx.API)))
	}))
	r.Post("/visors/{pk}/pty-whitelist/{op}", hv.ui2PtyWhitelistEdit())
	r.Post("/visors/{pk}/pty-fs-mounts/{op}", hv.ui2PtyFsMountsEdit())
}

func ui2PtyFsMountsOf(pk string, api visorapi.API) ui2.PtyFsMounts {
	ms, err := visorapi.PtyFsMountsRead(api)
	out := ui2.PtyFsMounts{PK: pk, Mounts: ms}
	if err != nil {
		out.Err = err.Error()
	}
	return out
}

// ui2PtyFsMountsEdit adds the mount in the form, removes the one at the form
// field dir, or replaces the one at old_dir (op edit), and answers with the
// whole section. The ops edit-open and edit-cancel only show or hide the edit
// form of the row at dir.
func (hv *Hypervisor) ui2PtyFsMountsEdit() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		op := r.PathValue("op")
		switch op {
		case "add", "rm", "edit", "edit-open", "edit-cancel":
		default:
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		if op == "edit-open" || op == "edit-cancel" {
			sec := ui2PtyFsMountsOf(r.PathValue("pk"), ctx.API)
			if op == "edit-open" {
				sec.EditDir = strings.TrimSpace(r.PostForm.Get("dir"))
			}
			hv.render(w, r, ui2.PtyFsMountsSection(sec))
			return
		}
		err := ui2PtyFsMountsApply(ctx.API, op, r.PostForm)
		sec := ui2PtyFsMountsOf(r.PathValue("pk"), ctx.API)
		if err != nil {
			if op == "edit" {
				sec.EditDir = strings.TrimSpace(r.PostForm.Get("old_dir"))
			}
			hv.render(w, r, ui2.PtyFsMountsSection(sec), ui2.Toast(hv.ui2ErrorText(r, err), true))
			return
		}
		toast := hv.ui2T(r, "pty-fs-mounts.added")
		switch op {
		case "rm":
			toast = hv.ui2T(r, "pty-fs-mounts.removed")
		case "edit":
			toast = hv.ui2T(r, "pty-fs-mounts.edited")
		}
		hv.render(w, r, ui2.PtyFsMountsSection(sec), ui2.Toast(toast, false))
	})
}

func ui2PtyFsMountsApply(api visorapi.API, op string, form url.Values) error {
	ms, err := visorapi.PtyFsMountsRead(api)
	if err != nil {
		return err
	}
	dir := strings.TrimSpace(form.Get("dir"))
	if dir == "" {
		return errUI2PtyFsMountNoDir
	}
	// A relative dir is left relative: the visor that mounts it resolves it,
	// and the hypervisor may run on another OS.
	dir = path.Clean(dir)
	if op == "rm" {
		if ms, err = visorapi.PtyFsMountsRemove(ms, dir); err != nil {
			return err
		}
		return visorapi.PtyFsMountsWrite(api, ms)
	}
	m := visorconfig.PtyFsMount{Dir: dir, RemoteRoot: strings.TrimSpace(form.Get("remote_root")), ReadOnly: form.Get("read_only") != "", LocalUser: strings.TrimSpace(form.Get("local_user"))}
	if err := m.PK.Set(strings.TrimSpace(form.Get("pk"))); err != nil {
		return err
	}
	if m.RemoteRoot == "/" {
		m.RemoteRoot = ""
	}
	if op == "edit" {
		// The transport is not in the form, so the saved one is kept.
		oldDir := path.Clean(strings.TrimSpace(form.Get("old_dir")))
		for _, e := range ms {
			if e.Dir == oldDir {
				m.Transport = e.Transport
			}
		}
		if ms, err = visorapi.PtyFsMountsReplace(ms, oldDir, m); err != nil {
			return err
		}
		return visorapi.PtyFsMountsWrite(api, ms)
	}
	return visorapi.PtyFsMountsWrite(api, visorapi.PtyFsMountsUpsert(ms, m))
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
