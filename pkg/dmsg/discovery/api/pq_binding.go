// Package api pkg/dmsg/discovery/api/pq_binding.go c3-net-discovery
//
// The first pq binding published for a key is kept and never replaced
// (docs/design/pq-identity.md §5, Phase 1).
package api

import (
	"context"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// pqBindingFirstEnforce checks entry.PQBinding and records it as the key's
// first binding. It returns disc.ErrPQBindingConflict when the key already
// has a different one. An entry without a binding passes.
func (a *API) pqBindingFirstEnforce(ctx context.Context, entry *disc.Entry) error {
	if entry.PQBinding == nil {
		return nil
	}
	if err := entry.PQBindingCheck(); err != nil {
		return err
	}
	record, err := json.Marshal(entry.PQBinding)
	if err != nil {
		return disc.ErrUnexpected
	}
	stored, err := a.db.PQBindingSetFirst(ctx, entry.Static, record)
	if err != nil {
		return err
	}
	var first pqbinding.Binding
	if err := json.Unmarshal(stored, &first); err != nil {
		return disc.ErrUnexpected
	}
	if !first.SameContent(entry.PQBinding) {
		return disc.ErrPQBindingConflict
	}
	return nil
}

// getPQBinding returns the first pq binding recorded for a key.
// URI: /dmsg-discovery/pq-binding/{pk}
// Method: GET
func (a *API) getPQBinding() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(r.PathValue("pk"))); err != nil {
			a.handleError(w, r, disc.ErrBadInput)
			return
		}
		stored, err := a.db.PQBinding(r.Context(), pk)
		if err != nil {
			a.handleError(w, r, err)
			return
		}
		var b pqbinding.Binding
		if err := json.Unmarshal(stored, &b); err != nil {
			a.handleError(w, r, disc.ErrUnexpected)
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, &b)
	}
}

// postPQRebind replaces a key's binding through the recovery key the stored
// binding commits to (docs/design/pq-identity.md §5). The stored binding is
// swapped atomically, so of two rebinds of one binding exactly one wins, and a
// replay names a binding that is no longer stored.
// URI: /dmsg-discovery/pq-binding/{pk}/rebind
// Method: POST
func (a *API) postPQRebind() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(r.PathValue("pk"))); err != nil {
			a.handleError(w, r, disc.ErrBadInput)
			return
		}
		var rebind pqbinding.Rebind
		if err := json.NewDecoder(r.Body).Decode(&rebind); err != nil || rebind.Binding == nil || rebind.Binding.PK != pk {
			a.handleError(w, r, disc.ErrBadInput)
			return
		}
		stored, err := a.db.PQBinding(r.Context(), pk)
		if err != nil {
			a.handleError(w, r, err)
			return
		}
		var current pqbinding.Binding
		if err := json.Unmarshal(stored, &current); err != nil {
			a.handleError(w, r, disc.ErrUnexpected)
			return
		}
		if err := rebind.Verify(&current); err != nil {
			a.handleError(w, r, err)
			return
		}
		next, err := json.Marshal(rebind.Binding)
		if err != nil {
			a.handleError(w, r, disc.ErrUnexpected)
			return
		}
		record, err := json.Marshal(disc.PQRebindRecord{At: time.Now().Unix(), Replaced: &current, Rebind: &rebind})
		if err != nil {
			a.handleError(w, r, disc.ErrUnexpected)
			return
		}
		replaced, err := a.db.PQBindingReplace(r.Context(), pk, stored, next, record)
		if err != nil {
			a.handleError(w, r, err)
			return
		}
		if !replaced {
			a.handleError(w, r, pqbinding.ErrRebindStale)
			return
		}
		a.log(r).WithField("pk", pk).WithField("pq_id", rebind.Binding.ID()).Info("pq binding replaced through its recovery key")
		httputil.WriteJSON(w, r, http.StatusOK, rebind.Binding)
	}
}

// getPQBindingHistory returns the rebinds of a key's binding, oldest first.
// URI: /dmsg-discovery/pq-binding/{pk}/history
// Method: GET
func (a *API) getPQBindingHistory() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(r.PathValue("pk"))); err != nil {
			a.handleError(w, r, disc.ErrBadInput)
			return
		}
		raw, err := a.db.PQBindingHistory(r.Context(), pk)
		if err != nil {
			a.handleError(w, r, err)
			return
		}
		records := make([]disc.PQRebindRecord, 0, len(raw))
		for _, b := range raw {
			var rec disc.PQRebindRecord
			if err := json.Unmarshal(b, &rec); err != nil {
				a.handleError(w, r, disc.ErrUnexpected)
				return
			}
			records = append(records, rec)
		}
		httputil.WriteJSON(w, r, http.StatusOK, records)
	}
}
