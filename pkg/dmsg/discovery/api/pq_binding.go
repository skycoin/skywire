// Package api pkg/dmsg/discovery/api/pq_binding.go c3-net-discovery
//
// The first pq binding published for a key is kept and never replaced
// (docs/design/pq-identity.md §5, Phase 1).
package api

import (
	"context"
	"net/http"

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
