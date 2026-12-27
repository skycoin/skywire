// Package api pkg/deployment/sd/api/service_ingest.go c3-net-discovery
//
// Server side of SD registration over CXO, beside authoritative HTTP, so it must not clobber
// it. Services no longer published expire by TTL, and there is no CXO delete.
package api

import (
	"context"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/servicedisc"
)

// IngestServiceFromCXO applies one entry from the CXO feed. An entry whose address is not
// the reporter's own PK is dropped, so a visor registers only its own services.
func (a *API) IngestServiceFromCXO(ctx context.Context, reporter cipher.PubKey, se servicedisc.Service) {
	if reporter == (cipher.PubKey{}) || !servicedisc.ServiceTypeKnown(se.Type) {
		return
	}
	if se.Addr.PubKey() != reporter {
		a.log.WithField("reporter", reporter).WithField("entry_pk", se.Addr.PubKey()).
			Debug("sd-reg-cxo: entry address is not the publishing visor; dropping")
		return
	}

	// If a record exists, refresh its TTL from the stored entry, which can never overwrite a
	// newer HTTP register.
	if stored, sErr := a.db.Service(ctx, se.Type, se.Addr); sErr == nil && stored != nil {
		if uErr := a.db.UpdateServiceAndHeartbeat(ctx, stored, stored.Version); uErr != nil {
			a.log.WithError(uErr).WithField("reporter", reporter).WithField("type", se.Type).
				Debug("sd-reg-cxo: TTL keepalive refresh failed")
			return
		}
		a.mirrorVisorServices(ctx, reporter)
		a.cxoPublisher.Load().PutEntry(stored)
		return
	}

	// A new visor entry needs the HTTP ipIsPublic() check of the remote address, which CXO lacks,
	// so it is left to HTTP.
	if se.Type == servicedisc.ServiceTypeVisor {
		return
	}
	// Mirror the HTTP handler's version gate for the exit types.
	if (se.Type == servicedisc.ServiceTypeVPN || se.Type == servicedisc.ServiceTypeSkysocks) && se.Version == "" {
		a.log.WithField("reporter", reporter).WithField("type", se.Type).
			Debug("sd-reg-cxo: " + ErrVisorVersionIsTooOld.Error() + "; dropping")
		return
	}

	// Insert without requiring geo, which is best-effort for these types.
	entry := se
	if uErr := a.db.UpdateServiceAndHeartbeat(ctx, &entry, entry.Version); uErr != nil {
		a.log.WithError(uErr).WithField("reporter", reporter).WithField("type", entry.Type).
			Debug("sd-reg-cxo: fresh registration failed")
		return
	}
	a.mirrorVisorServices(ctx, reporter)
	a.cxoPublisher.Load().PutEntry(&entry)
	a.log.WithField("reporter", reporter).WithField("type", entry.Type).
		Debug("sd-reg-cxo: fresh registration ingested")
}
