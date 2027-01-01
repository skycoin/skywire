// Package visor pkg/visor/hypervisor_handlers_ui2_transports.go c3-vis-core
package visor

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// The transports tab of the server rendered UI. Writes go through the JSON
// transport handlers.

func (hv *Hypervisor) ui2TransportsRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/transports", hv.ui2Transports(false))
	r.Get("/visors/{pk}/transports/body", hv.ui2Transports(true))
	r.Get("/visors/{pk}/transports/{tid}/details", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		t, _ := hv.ui2LoadTransports(ctx, r) //nolint:errcheck // t.Err has it
		for _, x := range t.List {
			if x.ID == r.PathValue("tid") {
				hv.render(w, r, ui2.TransportDetails(t, x))
				return
			}
		}
		http.NotFound(w, r)
	}))
	r.Post("/visors/{pk}/transports", hv.ui2TransportAdd())
	r.Delete("/visors/{pk}/transports/{tid}", hv.ui2TransportsRemove())
	r.Delete("/visors/{pk}/transports", hv.ui2TransportsRemove())
	r.Put("/visors/{pk}/transports/autoconnect", hv.ui2TransportWrite(func(hv *Hypervisor, w http.ResponseWriter, r *http.Request, _ *httpCtx) bool {
		return ui2CallAPI(w, r, hv.putPublicAutoconnect(), publicAutoconnectReq{PublicAutoconnect: r.FormValue("on") != ""})
	}, "transports.changes-made"))
	r.Put("/visors/{pk}/transports/public", hv.ui2TransportWrite(func(hv *Hypervisor, w http.ResponseWriter, r *http.Request, _ *httpCtx) bool {
		return ui2CallAPI(w, r, hv.putIsPublic(), isPublicResp{Public: r.FormValue("on") != ""})
	}, "transports.changes-made"))
	r.Put("/visors/{pk}/transports/persistent", hv.ui2TransportWrite(ui2SetPersistent, "transports.changes-made"))
	r.Put("/visors/{pk}/transports/port", hv.ui2TransportWrite(ui2SetTransportPort, "ui2.transports.port-saved"))
}

// ui2LoadTransports reads the tab. The error is the one of the transport list, without
// which the tab has nothing to show.
func (hv *Hypervisor) ui2LoadTransports(ctx *httpCtx, r *http.Request) (ui2.Transports, error) {
	pk := r.PathValue("pk")
	tps, listErr := ctx.API.Transports(nil, nil, true)
	pts, err := ctx.API.GetPersistentTransports()
	if listErr != nil {
		err = listErr
	}
	t := ui2.TransportsOf(pk, tps, pts)
	if err != nil {
		t.Err = err.Error()
	}
	hosts := hv.ui2HostNames()
	var rates map[string]float64
	if listErr == nil {
		rates = hv.transportRates.sample(pk, tps, time.Now())
	}
	for i := range t.List {
		x := &t.List[i]
		x.Host = hosts[x.Remote]
		if rate, ok := rates[x.ID]; ok {
			x.SetThroughput(rate)
		}
	}
	if types, err := ctx.API.TransportTypes(); err == nil {
		t.Types = types
	}
	t.Public = ctx.API.GetIsPublic()
	if raw, err := ctx.API.GetRuntimeConfig(); err == nil {
		var c struct {
			Transport struct {
				PublicAutoconnect bool `json:"public_autoconnect"`
				TransportPort     int  `json:"transport_port"`
			} `json:"transport"`
		}
		if json.Unmarshal(raw, &c) == nil {
			t.Autoconnect = c.Transport.PublicAutoconnect
			t.TransportPort = c.Transport.TransportPort
		}
	} else {
		// A phone keeps its config from a hypervisor (hypervisor_rpc_restricted).
		t.TransportPortHidden = true
		if s, err := ctx.API.Summary(); err == nil {
			t.Autoconnect = s.PublicAutoconnect
		}
	}
	t.Select(ui2.ParseListQuery(r.FormValue))
	return t, listErr
}

func (hv *Hypervisor) ui2Transports(body bool) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		t, err := hv.ui2LoadTransports(ctx, r)
		if body {
			// An empty list would read as if the visor had no transports.
			if err != nil {
				httputil.WriteJSON(w, r, http.StatusServiceUnavailable, err)
				return
			}
			hv.render(w, r, ui2.TransportsBody(t), ui2.TransportsSummary(t, true))
			return
		}
		hv.render(w, r, ui2.TransportsPage(t))
	})
}

type ui2TransportOp func(hv *Hypervisor, w http.ResponseWriter, r *http.Request, ctx *httpCtx) bool

// ui2TransportWrite runs op and answers with the refreshed tab body and a
// toast. op writes its own error.
func (hv *Hypervisor) ui2TransportWrite(op ui2TransportOp, done string) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		if !op(hv, w, r, ctx) {
			return
		}
		t, err := hv.ui2LoadTransports(ctx, r)
		hv.ui2TransportsWritten(w, r, t, err, done)
	})
}

// ui2TransportsWritten answers a write with the new list and a toast, or with the toast
// alone when the list could not be read.
func (hv *Hypervisor) ui2TransportsWritten(w http.ResponseWriter, r *http.Request, t ui2.Transports, listErr error, done string) {
	toast := ui2.Toast(hv.ui2T(r, done), false)
	if listErr != nil {
		w.Header().Set("HX-Reswap", "none")
		hv.render(w, r, toast)
		return
	}
	hv.render(w, r, ui2.TransportsBody(t), ui2.TransportsSummary(t, true), ui2.TransportsPort(t, true), toast)
}

// ui2SetTransportPort saves transport.transport_port. The visor binds the new
// port after it restarts, which the toast tells the user.
func ui2SetTransportPort(hv *Hypervisor, w http.ResponseWriter, r *http.Request, ctx *httpCtx) bool {
	port, err := strconv.Atoi(strings.TrimSpace(r.FormValue("port")))
	if err != nil || port < 0 || port > 65535 {
		httputil.WriteJSON(w, r, http.StatusBadRequest, errors.New(hv.ui2T(r, "ui2.transports.port-invalid")))
		return false
	}
	if _, err := ctx.API.SetConfigFields(map[string]json.RawMessage{"transport.transport_port": json.RawMessage(strconv.Itoa(port))}); err != nil {
		httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
		return false
	}
	return true
}

// ui2TransportAdd adds a transport and, when asked, makes it persistent.
func (hv *Hypervisor) ui2TransportAdd() http.HandlerFunc {
	return hv.ui2TransportWrite(func(hv *Hypervisor, w http.ResponseWriter, r *http.Request, ctx *httpCtx) bool {
		var remote cipher.PubKey
		if err := remote.Set(r.FormValue("remote")); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return false
		}
		tpType := r.FormValue("type")
		if r.FormValue("persistent") != "" {
			if !ui2EditPersistent(w, r, ctx, hv, remote, tpType, true) {
				return false
			}
		}
		body := struct {
			TpType string        `json:"transport_type"`
			Remote cipher.PubKey `json:"remote_pk"`
		}{tpType, remote}
		return ui2CallAPI(w, r, hv.postTransport(), body)
	}, "transports.dialog.success")
}

func ui2SetPersistent(hv *Hypervisor, w http.ResponseWriter, r *http.Request, ctx *httpCtx) bool {
	var pk cipher.PubKey
	if err := pk.Set(r.FormValue("pk")); err != nil {
		httputil.WriteJSON(w, r, http.StatusBadRequest, err)
		return false
	}
	return ui2EditPersistent(w, r, ctx, hv, pk, r.FormValue("type"), r.FormValue("on") != "")
}

// ui2EditPersistent adds the transport to the persistent list or takes it
// off, and saves the list through the JSON handler.
func ui2EditPersistent(w http.ResponseWriter, r *http.Request, ctx *httpCtx, hv *Hypervisor, pk cipher.PubKey, tpType string, on bool) bool {
	cur, err := ctx.API.GetPersistentTransports()
	if err != nil {
		httputil.WriteJSON(w, r, http.StatusInternalServerError, err)
		return false
	}
	next := make([]transport.PersistentTransports, 0, len(cur)+1)
	for _, p := range cur {
		if p.PK != pk || string(p.NetType) != tpType {
			next = append(next, p)
		}
	}
	if on {
		next = append(next, transport.PersistentTransports{PK: pk, NetType: tptypes.Type(tpType)})
	}
	return ui2CallAPI(w, r, hv.putPersistentTransports(), next)
}
