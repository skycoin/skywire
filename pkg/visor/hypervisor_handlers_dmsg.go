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

// --- Per-visor variants used by the hvui's per-visor DMSG tab. ---
// withCtx + visorCtx hands us an API value that is either the local
// visor (directly) or an rpcClient to a remote visor — either way,
// calling DmsgSessions / DmsgConnectAll / SetDmsgSessionsCount on it
// reaches the right backend. (The HVDmsg* dispatchers exist for the
// nested-hypervisor case which doesn't apply to the hvui.)

func (hv *Hypervisor) getDmsgSummary() []dmsgtracker.DmsgClientSummary {
	pks := make([]cipher.PubKey, 0, len(hv.remoteVisors)+1)
	if hv.visor != nil {
		pks = append(pks, hv.visor.conf.PK) // always track self
	}

	// Track dmsg round-trip ONLY for visors that are currently
	// connected — i.e. answered a Summary RPC within cacheFreshWindow.
	// remoteVisors accumulates every visor that ever connected (it's
	// pruned on a broken-conn Summary in the UI handler, but only while
	// the UI is polling), so tracking it directly made the dmsg-tracker
	// re-resolve + ping long-disconnected peers every cycle — hammering
	// the dmsg-discovery (the source of the 202 → HTTP-fallback churn)
	// and emitting "Failed to re-create dmsgtracker" warns for dead
	// peers. A disconnected visor stops refreshing its summaryCache
	// entry and ages out here, so the tracker follows live connections.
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

// postNetwork takes the host app's report of the network: {"event":"moved"}
// when the phone changed network, which refreshes everything the visor
// advertises (dmsg sessions included), and the system's metered flag, which
// can switch the visor's mode. It answers with the visor's network section.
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
