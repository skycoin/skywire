// Package api pkg/dmsg/discovery/api/registration_ingest.go c3-net-discovery
//
// Registration-over-CXO ingest: the server side of the fan-in path where
// visors publish their own signed discovery entry as a CXO feed instead
// of re-PUTting it over HTTP on a timer (each PUT a fresh Noise + PQ
// handshake — the load that dominates dmsg-discovery CPU). The CXO
// aggregator (pkg/dmsg/discovery/regcxo) calls IngestEntryFromCXO for
// each entry it replicates.
package api

import (
	"context"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// IngestEntryFromCXO applies a client discovery entry received over the
// registration-over-CXO feed. reporter is the feed's publisher PK (the
// visor); it MUST equal entry.Static since a visor may only publish its
// own entry.
//
// It mirrors the validation and side effects of the HTTP setEntry handler
// (Validate, VerifySignature, sequence-iteration guard, SetEntry, DHT
// mirror, clients-by-server CXO publish, heartbeat) with ONE difference:
// a stale-or-equal sequence is a silent idempotent no-op rather than an
// error. During the migration a visor dual-writes the same entry over
// HTTP and CXO, so whichever path lands first wins and the other simply
// finds the store already at that sequence. Keep this in sync with
// (*API).setEntry — deliberately duplicated (not refactored out of the
// hot HTTP path) to keep this additive, opt-in path from touching
// production registration behavior.
func (a *API) IngestEntryFromCXO(ctx context.Context, entry *disc.Entry, reporter cipher.PubKey) {
	if entry == nil {
		return
	}
	// This path carries CLIENT registration, so an entry with no client half
	// has nothing to register here.
	//
	// A server half alongside it IS accepted. A visor running the in-process
	// dmsg server on its own key has one entry carrying both sections, and
	// rejecting it would force that visor back onto the HTTP re-PUT this
	// whole path exists to avoid — a fresh Noise+PQ handshake per refresh,
	// which is what dominated dmsg-discovery CPU. It grants nothing new:
	// entry.Static == reporter is enforced below, so a visor can only ever
	// publish its OWN key, and the HTTP path already accepts a server entry
	// from that same key under the same signature check.
	if entry.Client == nil {
		log.WithField("reporter", reporter).Debug("registration-cxo: ignoring entry with no client section")
		return
	}
	// A visor may only publish its OWN entry: the feed PK (reporter) signs
	// the Root and entry.Static is what the entry signature covers.
	// Requiring them equal stops a visor from registering another PK.
	if entry.Static != reporter {
		log.WithField("reporter", reporter).WithField("entry_pk", entry.Static).
			Warn("registration-cxo: entry.Static != feed PK; dropping")
		return
	}
	// Client entries skip timestamp validation (they no longer refresh on a
	// timer), matching setEntry's validateTimestamp=false for clients.
	if err := entry.Validate(false); err != nil {
		log.WithError(err).WithField("reporter", reporter).Debug("registration-cxo: entry validation failed")
		return
	}
	if err := entry.VerifySignature(); err != nil {
		log.WithField("reporter", reporter).Debug("registration-cxo: signature verification failed")
		return
	}
	// A refused pq binding is dropped and the entry kept. The entry signature
	// does not cover the binding, and the HTTP path reports the refusal.
	if err := a.pqBindingFirstEnforce(ctx, entry); err != nil {
		log.WithError(err).WithField("reporter", reporter).Debug("registration-cxo: pq binding refused; dropping it")
		entry.PQBinding = nil
	}

	old, err := a.db.Entry(ctx, entry.Static)
	if err == disc.ErrKeyNotFound {
		if e := a.db.SetEntry(ctx, entry, a.clientEntryTTL); e != nil {
			log.WithError(e).WithField("reporter", reporter).Debug("registration-cxo: SetEntry (insert) failed")
			return
		}
		a.afterEntrySetFromCXO(ctx, nil, entry)
		return
	}
	if err != nil {
		log.WithError(err).WithField("reporter", reporter).Debug("registration-cxo: store lookup failed")
		return
	}
	// Stale: we already hold a strictly newer entry — never roll back.
	if entry.Sequence < old.Sequence {
		return
	}
	// Equal sequence = the feed's periodic no-change heartbeat. The content
	// didn't change, so there's nothing to re-mirror, but this is precisely
	// the signal that replaces the HTTP keepalive re-PUT: refresh the stored
	// entry's TTL (and the uptime heartbeat) off the STORED entry so the
	// visor's registration stays alive without a Noise+PQ handshake. Refresh
	// off `old`, not the incoming entry, so an equal-sequence body we can't
	// distinguish from the canonical one can never overwrite it.
	if entry.Sequence == old.Sequence {
		if e := a.db.SetEntry(ctx, old, a.clientEntryTTL); e != nil {
			log.WithError(e).WithField("reporter", reporter).Debug("registration-cxo: TTL refresh failed")
			return
		}
		_ = a.db.RecordHeartbeat(ctx, old.Static, old.ClientType) //nolint:errcheck
		return
	}
	if err := old.ValidateIteration(entry); err != nil {
		// A sequence gap or non-monotonic timestamp — let the HTTP path,
		// which has the read-modify-write retry, own the reconciliation.
		log.WithError(err).WithField("reporter", reporter).Debug("registration-cxo: iteration invalid; deferring to HTTP")
		return
	}
	if e := a.db.SetEntry(ctx, entry, a.clientEntryTTL); e != nil {
		log.WithError(e).WithField("reporter", reporter).Debug("registration-cxo: SetEntry (update) failed")
		return
	}
	a.afterEntrySetFromCXO(ctx, old, entry)
	log.WithField("reporter", reporter).WithField("sequence", entry.Sequence).
		Debug("registration-cxo: entry ingested")
}

// afterEntrySetFromCXO fans the post-store side effects that setEntry runs
// inline: DHT mirror, clients-by-server CXO fan-out, and the uptime
// heartbeat. All are best-effort and nil-safe.
func (a *API) afterEntrySetFromCXO(ctx context.Context, old, entry *disc.Entry) {
	if a.dhtMirror != nil {
		a.dhtMirror.Mirror(entry.Static, entry, entry.Sequence)
	}
	a.cxoPublisher.PublishSetEntry(old, entry)
	_ = a.db.RecordHeartbeat(ctx, entry.Static, entry.ClientType) //nolint:errcheck
}
