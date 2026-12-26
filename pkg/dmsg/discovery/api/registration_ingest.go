// Package api pkg/dmsg/discovery/api/registration_ingest.go c3-net-discovery
//
// Server side of registration over CXO, where visors publish their signed entry as a feed
// instead of repeated HTTP PUTs. pkg/dmsg/discovery/regcxo feeds it.
package api

import (
	"context"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// IngestEntryFromCXO applies a CXO entry, requiring reporter to equal entry.Static. A stale
// sequence is a silent no-op. Keep it in sync with (*API).setEntry.
func (a *API) IngestEntryFromCXO(ctx context.Context, entry *disc.Entry, reporter cipher.PubKey) {
	if entry == nil {
		return
	}
	// Only client registration is carried here. A dual entry with a server half is accepted, as
	// it is the visor's own key and rejecting it forces HTTP re-PUTs.
	if entry.Client == nil {
		log.WithField("reporter", reporter).Debug("registration-cxo: ignoring entry with no client section")
		return
	}
	// A visor may only publish its own entry, so the feed PK must equal entry.Static.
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

	if !a.serverAddressAllowed(entry.Server) {
		log.WithField("reporter", reporter).Debug("registration-cxo: server address refused")
		return
	}
	a.assignServerType(entry)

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
	// An equal sequence is the keepalive, so refresh the TTL from the stored entry. The
	// incoming body must never overwrite it.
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

// afterEntrySetFromCXO runs setEntry's side effects (DHT mirror, CXO fan-out, uptime), all
// best-effort and nil-safe.
func (a *API) afterEntrySetFromCXO(ctx context.Context, old, entry *disc.Entry) {
	if a.dhtMirror != nil {
		a.dhtMirror.Mirror(entry.Static, entry, entry.Sequence)
	}
	a.cxoPublisher.PublishSetEntry(old, entry)
	_ = a.db.RecordHeartbeat(ctx, entry.Static, entry.ClientType) //nolint:errcheck
}
