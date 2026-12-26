// Package visor pkg/visor/hypervisor_handlers_dmsg.go c3-vis-core
package visor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// DmsgReconnectResult reports how many sessions postDmsgReconnect tore down.
type DmsgReconnectResult struct {
	SessionsClosed int `json:"sessions_closed"`
}

// Per-visor variants for the hvui's DMSG tab. The API value reaches the local or remote
// visor, so the HVDmsg* dispatchers are not needed here.

func (hv *Hypervisor) getDmsgSummary() []dmsgtracker.DmsgClientSummary {
	pks := make([]cipher.PubKey, 0, len(hv.remoteVisors)+1)
	if hv.visor != nil {
		pks = append(pks, hv.visor.conf.PK) // always track self
	}

	// Track dmsg round-trip only for visors seen within cacheFreshWindow. Tracking all of
	// remoteVisors kept pinging dead peers and hammered dmsg-discovery.
	hv.mu.RLock()
	remotes := make([]cipher.PubKey, 0, len(hv.remoteVisors))
	for pk := range hv.remoteVisors {
		remotes = append(remotes, pk)
	}
	hv.mu.RUnlock()

	now := time.Now()
	hv.summaryCacheMx.RLock()
	for _, pk := range remotes {
		if c, ok := hv.summaryCache[pk]; ok && now.Sub(c.seenAt) < cacheFreshWindow {
			pks = append(pks, pk)
		}
	}
	hv.summaryCacheMx.RUnlock()

	if hv.visor.isDTMReady() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return hv.visor.dmsgTracker.manager.GetBulk(ctx, pks)
	}
	return []dmsgtracker.DmsgClientSummary{}
}

// postNetwork takes the host app's network report, "moved" or the metered flag, which can
// refresh advertisements or switch mode. It returns the network section.
func (hv *Hypervisor) postNetwork() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.visor == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable, map[string]string{"error": "visor not available"})
			return
		}
		var ev visorapi.NetworkEvent
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ev); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": "bad network event: " + err.Error()})
			return
		}
		if err := hv.visor.NetworkEvent(ev); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, hv.visor.NetworkState())
	}
}
