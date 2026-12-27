// Package api pkg/deployment/tpd/api/cxo_register.go c3-net-discovery
//
// CXO register and deregister entry points. The reporter must be an edge of the entry,
// since the Root signature proves the signer but not the leaf's content.
package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/transport"
)

// RegisterTransportFromCXO applies a visor's published entry like the v3 HTTP handler. It
// returns an error on auth or store failure.
func (api *API) RegisterTransportFromCXO(ctx context.Context, entry *transport.Entry, reporter cipher.PubKey, version string) error {
	if entry == nil {
		return errors.New("nil entry")
	}
	if entry.EdgeIndex(reporter) < 0 {
		return fmt.Errorf("reporter %s is not an edge of entry %s", reporter, entry.ID)
	}
	if !entry.IDValid() {
		return fmt.Errorf("entry %s does not have the ID of its edges and type", entry.ID)
	}

	sEntry := &transport.SignedEntry{Entry: entry, Version: version}
	if err := api.store.RegisterTransportsBatch(ctx, reporter, []*transport.SignedEntry{sEntry}); err != nil {
		return fmt.Errorf("register batch: %w", err)
	}

	// Record the per-transport heartbeat, as the HTTP v3 handler does. The store skips entries
	// without a usable Type.
	if err := api.store.RecordTransportHeartbeat(ctx, entry.ID, string(entry.Type), time.Time{}); err != nil {
		// Best-effort — uptime is auxiliary and the store layer logs.
		_ = err //nolint:errcheck
	}

	touchedEdges := map[cipher.PubKey]struct{}{
		entry.Edges[0]: {},
		entry.Edges[1]: {},
	}
	api.mirrorEdges(ctx, touchedEdges)

	if err := api.store.RecordHeartbeat(ctx, reporter, version); err != nil {
		// Best-effort — visor-level heartbeat is auxiliary.
		_ = err //nolint:errcheck
	}
	return nil
}

// DeregisterTransportFromCXO applies a visor's tombstone. An unknown ID is a no-op, which is
// normal after TPD-side eviction.
func (api *API) DeregisterTransportFromCXO(ctx context.Context, id uuid.UUID, reporter cipher.PubKey) error {
	existing, err := api.store.GetTransportByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrTransportNotFound) {
			return nil
		}
		return fmt.Errorf("lookup existing: %w", err)
	}
	if existing.EdgeIndex(reporter) < 0 {
		return fmt.Errorf("reporter %s is not an edge of existing entry %s", reporter, id)
	}

	if err := api.store.DeregisterTransport(ctx, id); err != nil {
		return fmt.Errorf("deregister: %w", err)
	}
	api.reconcile.forgetID(id)

	touchedEdges := map[cipher.PubKey]struct{}{
		existing.Edges[0]: {},
		existing.Edges[1]: {},
	}
	api.mirrorEdges(ctx, touchedEdges)
	return nil
}

// ReconcileTransportsFromCXO applies a visor's full list (transports/list). It registers or
// refreshes each entry and deregisters the reporter's absent ones.
func (api *API) ReconcileTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error {
	return api.reconcileFromCXO(ctx, entries, reporter, version, true)
}

// RefreshTransportsFromCXO is ReconcileTransportsFromCXO without deletes, for a list known
// to be old, whose absences prove nothing and could remove fresh entries.
func (api *API) RefreshTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error {
	return api.reconcileFromCXO(ctx, entries, reporter, version, false)
}

func (api *API) reconcileFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string, deregisterAbsent bool) error {
	// The signed Root shows the visor is present, so record it first and early returns do not
	// lose its uptime.
	if err := api.store.RecordHeartbeat(ctx, reporter, version); err != nil {
		_ = err //nolint:errcheck // visor-level heartbeat is auxiliary
	}
	// Accept only entries the reporter is actually an edge of (auth parity with the
	// per-entry path); build the authoritative keep-set.
	keep := make(map[uuid.UUID]struct{}, len(entries))
	accepted := make([]*transport.Entry, 0, len(entries))
	// Each accepted entry adds at most its remote edge to the reporter.
	touchedEdges := make(map[cipher.PubKey]struct{}, len(entries)+1)
	for _, e := range entries {
		if e == nil || e.EdgeIndex(reporter) < 0 {
			continue
		}
		keep[e.ID] = struct{}{}
		accepted = append(accepted, e)
		touchedEdges[e.Edges[0]] = struct{}{}
		touchedEdges[e.Edges[1]] = struct{}{}
	}

	// Write new or changed entries, extend unchanged ones that are due and record due heartbeats
	// in one pipeline each (see reconcileThrottle).
	bs, batched := api.store.(store.BatchStore)
	now := time.Now()
	toRegister, toTouch, toHeartbeat := api.reconcile.plan(now, accepted)
	if deregisterAbsent { // a known-old list says nothing about what its reporter lists now
		api.reconcile.listed(now, reporter, accepted)
	}
	if !batched {
		// A store without batch writes refreshes by rewriting.
		toRegister = append(toRegister, toTouch...)
		toTouch = nil
	}
	if len(toRegister) > 0 {
		signed := make([]*transport.SignedEntry, 0, len(toRegister))
		for _, e := range toRegister {
			signed = append(signed, &transport.SignedEntry{Entry: e, Version: version})
		}
		if err := api.store.RegisterTransportsBatch(ctx, reporter, signed); err != nil {
			api.reconcile.forget(toRegister)
			return fmt.Errorf("register batch: %w", err)
		}
	}
	if len(toTouch) > 0 {
		ids := make([]uuid.UUID, len(toTouch))
		for i, e := range toTouch {
			ids[i] = e.ID
		}
		missing, err := bs.TouchTransports(ctx, reporter, ids)
		if err != nil {
			api.reconcile.forget(toTouch) // rewritten in full next snapshot
		}
		// Register listed transports whose key is gone again, since touching them only renews the
		// mark and they stay missing until TPD restarts.
		if len(missing) > 0 {
			api.registerAgain(ctx, reporter, version, toTouch, missing)
		}
	}
	if batched {
		if err := bs.RecordTransportHeartbeats(ctx, toHeartbeat, time.Time{}); err != nil {
			_ = err //nolint:errcheck // uptime is auxiliary; store logs
		}
	} else {
		for _, e := range toHeartbeat {
			if ctx.Err() != nil {
				break // the rest would fail at once; they come due again next gap
			}
			if err := api.store.RecordTransportHeartbeat(ctx, e.ID, string(e.Type), time.Time{}); err != nil {
				_ = err //nolint:errcheck // uptime is auxiliary; store logs
			}
		}
	}
	if !deregisterAbsent {
		api.mirrorEdges(ctx, touchedEdges)
		return nil
	}
	// Deregister the reporter's transports absent from the snapshot, unless the other edge
	// still lists them (reconcileThrottle.listedByOther).
	existing, err := api.edgeTransportsExcept(ctx, reporter, keep)
	if err != nil {
		// ErrTransportNotFound means no prior transports, so there is nothing to deregister and it
		// is not a failure.
		if errors.Is(err, store.ErrTransportNotFound) {
			return nil
		}
		return fmt.Errorf("get existing: %w", err)
	}
	var absent []*transport.Entry
	for _, e := range existing {
		if _, ok := keep[e.ID]; !ok && !api.reconcile.listedByOther(now, reporter, e) {
			absent = append(absent, e)
		}
	}
	var removed []*transport.Entry
	if batched && len(absent) > 0 {
		ids := make([]uuid.UUID, len(absent))
		for i, e := range absent {
			ids[i] = e.ID
		}
		// Best-effort — a failed delete self-corrects on the next snapshot.
		removed, _ = bs.DeregisterTransports(ctx, ids) //nolint:errcheck
	} else {
		for _, e := range absent {
			if err := api.store.DeregisterTransport(ctx, e.ID); err != nil {
				// Best-effort — a failed absent-deregister self-corrects on the next
				// snapshot; the aggregator logs if the whole reconcile returns an error.
				continue
			}
			removed = append(removed, e)
		}
	}
	for _, e := range removed {
		touchedEdges[e.Edges[0]] = struct{}{}
		touchedEdges[e.Edges[1]] = struct{}{}
	}
	// Forget the removed marks, shared by both edges, or the other edge's next snapshot skips
	// re-registering a transport it still has.
	api.reconcile.forget(removed)

	api.mirrorEdges(ctx, touchedEdges)
	return nil
}

// registerAgain writes in full the touched entries missing from the store. On failure it
// clears their marks, so the next snapshot writes them.
func (api *API) registerAgain(ctx context.Context, reporter cipher.PubKey, version string, touched []*transport.Entry, missing []uuid.UUID) {
	gone := make(map[uuid.UUID]struct{}, len(missing))
	for _, id := range missing {
		gone[id] = struct{}{}
	}
	again := make([]*transport.Entry, 0, len(missing))
	signed := make([]*transport.SignedEntry, 0, len(missing))
	for _, e := range touched {
		if _, ok := gone[e.ID]; ok {
			again = append(again, e)
			signed = append(signed, &transport.SignedEntry{Entry: e, Version: version})
		}
	}
	if err := api.store.RegisterTransportsBatch(ctx, reporter, signed); err != nil {
		api.reconcile.forget(again)
	}
}

// edgeTransportsExcept lists pk's transports that are not in keep, and
// ErrTransportNotFound when pk has none at all.
func (api *API) edgeTransportsExcept(ctx context.Context, pk cipher.PubKey, keep map[uuid.UUID]struct{}) ([]*transport.Entry, error) {
	if es, ok := api.store.(store.EdgeExceptStore); ok {
		return es.GetTransportsByEdgeExcept(ctx, pk, keep)
	}
	return api.store.GetTransportsByEdgeNoLatency(ctx, pk)
}
