// Package visor pkg/visor/hypervisor_handlers_pair.go c3-vis-core
// Pre-auth pairing endpoints (#4484 stage 5) outside the session group. The single-use
// code is the credential and is revoked after a few wrong attempts.
package visor

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
)

// getPairStatus — GET /pair/status?pk=<hex>: whether pk is paired (trusted)
// or pending, plus its fingerprint for the operator to match on the board.
func (hv *Hypervisor) getPairStatus() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.visor == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, "no visor behind this hypervisor")
			return
		}
		var pk cipher.PubKey
		if err := pk.Set(r.URL.Query().Get("pk")); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, "pk: "+err.Error())
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, hv.visor.PairStatusOf(pk))
	}
}

type pairRequest struct {
	PK   cipher.PubKey `json:"pk"`
	Code string        `json:"code"`
}

// postPair approves pk if code is an outstanding one-time code. Every failure is the same
// 403, so a guess learns nothing.
func (hv *Hypervisor) postPair() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.visor == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, "no visor behind this hypervisor")
			return
		}
		var req pairRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, "body: "+err.Error())
			return
		}
		if err := hv.visor.PairWithCode(req.PK, req.Code); err != nil {
			if errors.Is(err, ErrPairCodeInvalid) {
				httputil.WriteJSON(w, r, http.StatusForbidden, ErrPairCodeInvalid.Error())
				return
			}
			httputil.WriteJSON(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, hv.visor.PairStatusOf(req.PK))
	}
}
