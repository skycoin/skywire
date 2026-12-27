// Package visor pkg/visor/hypervisor_handlers_ui2_skynet.go c3-vis-core
package visor

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// The skynet tab: forwarded ports and reverse proxies. Writes go through
// the JSON handlers the Angular tab calls.

func (hv *Hypervisor) ui2SkynetRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/skynet", hv.ui2Skynet(""))
	for _, op := range []string{"ports", "toggle", "whitelist-add", "whitelist-remove", "remove", "connect", "disconnect",
		"site-add", "site-save", "site-remove", "site-whitelist-add", "site-whitelist-remove"} {
		r.Post("/visors/{pk}/skynet/"+op, hv.ui2Skynet(op))
	}
}

func ui2LoadSkynet(api visorapi.API, pk string) ui2.Skynet {
	s := ui2.Skynet{PK: pk}
	ports, err := api.ListForwardedPorts()
	if err != nil {
		s.Err = err.Error()
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].Port < ports[j].Port })
	s.Ports = ports
	if list, err := api.ContactsList(); err == nil {
		s.Names = contacts.Names(list)
	}
	if fw, err := api.ListRawTCP(); err == nil {
		b, _ := json.Marshal(fw) //nolint:errcheck
		var m map[string]ui2.SkynetForward
		if json.Unmarshal(b, &m) == nil {
			for id, f := range m {
				f.ID = id
				s.Forwards = append(s.Forwards, f)
			}
			sort.Slice(s.Forwards, func(i, j int) bool { return s.Forwards[i].LocalPort < s.Forwards[j].LocalPort })
		}
	}
	return s
}

// ui2ParsePKs reads public keys separated by commas or spaces.
func ui2ParsePKs(raw string) ([]cipher.PubKey, error) {
	var pks []cipher.PubKey
	for _, f := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == '\r' }) {
		var pk cipher.PubKey
		if err := pk.Set(f); err != nil {
			return nil, errors.New(f)
		}
		if !slices.Contains(pks, pk) {
			pks = append(pks, pk)
		}
	}
	return pks, nil
}

// ui2WhitelistChange is wl with pks added or taken out.
func ui2WhitelistChange(wl, pks []cipher.PubKey, add bool) []cipher.PubKey {
	kept := slices.DeleteFunc(slices.Clone(wl), func(pk cipher.PubKey) bool { return slices.Contains(pks, pk) })
	if add {
		kept = append(kept, pks...)
	}
	return kept
}

// ui2SiteError is a problem with a site form, as a translation key.
type ui2SiteError struct{ key, name string }

func (e *ui2SiteError) Error() string { return e.key + " " + e.name }

// ui2SiteChange applies a site form to the vhosts vs. A change keeps every
// setting of the site that its form does not show.
func ui2SiteChange(r *http.Request, op string, vs []visorapi.Vhost) ([]visorapi.Vhost, error) {
	name := strings.ToLower(strings.TrimSpace(r.FormValue("site")))
	at := slices.IndexFunc(vs, func(v visorapi.Vhost) bool { return v.Name == name })
	vh := visorapi.Vhost{Name: name}
	switch {
	case op == "site-add" && at >= 0:
		return nil, &visorapi.VhostNameTakenError{Name: name, Owner: name}
	case op != "site-add" && at < 0:
		return nil, &ui2SiteError{key: "ui2.skynet.site-missing", name: name}
	case at >= 0:
		vh = vs[at]
	}
	if op == "site-remove" {
		out, _ := visorapi.VhostsWithout(vs, name)
		return out, nil
	}
	if op != "site-save" {
		pks, err := ui2ParsePKs(r.FormValue("whitelist"))
		if err != nil {
			return nil, &ui2SiteError{key: "ui2.skynet.bad-pk", name: err.Error()}
		}
		vh.Whitelist = ui2WhitelistChange(vh.Whitelist, pks, op != "site-whitelist-remove")
	}
	if op == "site-add" || op == "site-save" {
		vh.Aliases = strings.FieldsFunc(strings.ToLower(r.FormValue("aliases")), func(c rune) bool { return c == ',' || c == ' ' })
		vh.PreserveHost = r.FormValue("preserve_host") != ""
		if !vh.VisorPages {
			addr, err := visorapi.VhostProxyAddr(strings.TrimSpace(r.FormValue("proxy_addr")))
			if err != nil {
				return nil, &ui2SiteError{key: "ui2.skynet.bad-target"}
			}
			vh.ProxyAddr = addr
		}
	}
	return visorapi.VhostsWith(vs, vh)
}

func (hv *Hypervisor) ui2SiteErrorText(r *http.Request, err error) string {
	var form *ui2SiteError
	var name *visorapi.VhostNameError
	var taken *visorapi.VhostNameTakenError
	switch {
	case errors.As(err, &form):
		return hv.ui2T(r, form.key, "name", form.name, "pk", form.name)
	case errors.As(err, &name):
		return hv.ui2T(r, "ui2.skynet.bad-site-name", "name", name.Name)
	case errors.As(err, &taken):
		return hv.ui2T(r, "ui2.skynet.site-taken", "name", taken.Name, "owner", taken.Owner)
	}
	return err.Error()
}

func (hv *Hypervisor) ui2Skynet(op string) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		pk := r.PathValue("pk")
		if op == "" {
			hv.render(w, r, ui2.SkynetPage(ui2LoadSkynet(ctx.API, pk)))
			return
		}
		port, _ := strconv.Atoi(r.FormValue("port")) //nolint:errcheck
		load := func() ui2.Skynet {
			s := ui2LoadSkynet(ctx.API, pk)
			if strings.HasPrefix(op, "whitelist-") {
				s.AccessOpen = port
			}
			if strings.HasPrefix(op, "site-") && op != "site-add" {
				s.SiteOpen = r.FormValue("site")
			}
			return s
		}
		fail := func(msg string) { hv.render(w, r, ui2.SkynetBody(load()), ui2.Toast(msg, true)) }
		find := func() (visorapi.ForwardedPort, bool) {
			ports, err := ctx.API.ListForwardedPorts()
			if err == nil {
				for _, p := range ports {
					if p.Port == port {
						return p, true
					}
				}
			}
			return visorapi.ForwardedPort{}, false
		}
		if strings.HasPrefix(op, "site-") {
			port = visorapi.VhostsPort
		}
		// save stores fp, a new entry or a changed one.
		save := func(fp visorapi.ForwardedPort, found bool) bool {
			if found {
				return ui2CallAPI(w, r, hv.postUpdateForwardedPort(), fp)
			}
			return ui2CallAPI(w, r, hv.postRegisterForwardedPort(), fp)
		}
		var ok bool
		switch op {
		case "site-add", "site-save", "site-remove", "site-whitelist-add", "site-whitelist-remove":
			fp, found := find()
			fp.Port = port
			vhosts, err := ui2SiteChange(r, op, fp.Vhosts)
			if err != nil {
				fail(hv.ui2SiteErrorText(r, err))
				return
			}
			fp.Vhosts = vhosts
			ok = save(fp, found)
		case "ports":
			if port < 1 || port > 65535 {
				fail(hv.ui2T(r, "ui2.skynet.bad-port"))
				return
			}
			wl, err := ui2ParsePKs(r.FormValue("whitelist"))
			if err != nil {
				fail(hv.ui2T(r, "ui2.skynet.bad-pk", "pk", err.Error()))
				return
			}
			local, _ := strconv.Atoi(r.FormValue("local_port")) //nolint:errcheck
			fp := visorapi.ForwardedPort{
				Port: port, LocalPort: local, ProxyAddr: strings.TrimSpace(r.FormValue("proxy_addr")),
				Label: strings.TrimSpace(r.FormValue("label")), Description: strings.TrimSpace(r.FormValue("description")),
				Skynet: r.FormValue("skynet") != "", DMSG: r.FormValue("dmsg") != "", ShowOnLanding: r.FormValue("show_on_landing") != "",
				Whitelist: wl, ModelKeyFile: strings.TrimSpace(r.FormValue("model_key_file")),
			}
			// The sites share the port 80 entry with its website.
			if port == visorapi.VhostsPort {
				old, _ := find()
				fp.Vhosts, fp.HideSites = old.Vhosts, old.HideSites
			}
			ok = ui2CallAPI(w, r, hv.postRegisterForwardedPort(), fp)
		case "toggle", "whitelist-add", "whitelist-remove":
			fp, found := find()
			if !found {
				fail(hv.ui2T(r, "ui2.skynet.bad-port"))
				return
			}
			if op == "toggle" {
				switch r.FormValue("field") {
				case "skynet":
					fp.Skynet = !fp.Skynet
				case "dmsg":
					fp.DMSG = !fp.DMSG
				case "show_on_landing":
					fp.ShowOnLanding = !fp.ShowOnLanding
				}
			} else {
				pks, err := ui2ParsePKs(r.FormValue("whitelist"))
				if err != nil {
					fail(hv.ui2T(r, "ui2.skynet.bad-pk", "pk", err.Error()))
					return
				}
				fp.Whitelist = ui2WhitelistChange(fp.Whitelist, pks, op == "whitelist-add")
			}
			ok = ui2CallAPI(w, r, hv.postUpdateForwardedPort(), fp)
		case "remove":
			if fp, found := find(); found && len(fp.Vhosts) > 0 {
				ok = save(fp.WebsiteRemoved(), true)
				break
			}
			ok = ui2CallAPI(w, r, hv.postDeregisterSkynetPort(), map[string]int{"port": port})
		case "connect":
			var rpk cipher.PubKey
			if err := rpk.Set(strings.TrimSpace(r.FormValue("remote_pk"))); err != nil {
				fail(hv.ui2T(r, "ui2.skynet.bad-pk", "pk", r.FormValue("remote_pk")))
				return
			}
			rp, _ := strconv.Atoi(r.FormValue("remote_port")) //nolint:errcheck
			lp, _ := strconv.Atoi(r.FormValue("local_port"))  //nolint:errcheck
			if rp < 1 || rp > 65535 || lp < 1 || lp > 65535 {
				fail(hv.ui2T(r, "ui2.skynet.bad-port"))
				return
			}
			shared := r.FormValue("shared") != ""
			ok = ui2CallAPI(w, r, hv.postSkynetConnect(), map[string]any{"network": r.FormValue("network"), "remote_pk": rpk, "remote_port": rp, "local_port": lp, "shared": shared})
			if ok && !shared {
				if s := load(); s.ForwardShared(lp) {
					hv.render(w, r, ui2.SkynetBody(s), ui2.Toast(hv.ui2T(r, "ui2.skynet.shared-old-visor"), true))
					return
				}
			}
		case "disconnect":
			ok = ui2CallAPI(w, r, hv.postSkynetDisconnect(), map[string]string{"id": r.FormValue("id")})
		}
		if !ok {
			return
		}
		hv.render(w, r, ui2.SkynetBody(load()), ui2.Toast(hv.ui2T(r, "apps.operation-completed"), false))
	})
}
