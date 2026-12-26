// Package visor pkg/visor/api_network_view.go c3-vis-core
// NetworkView combines SD, TPD and uptime data per PK, as `cli sd` prints. It is cached on
// the visor to absorb UI polls.
package visor

import (
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/visor/netview"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// NetworkViewEntry aliases the pkg/visor/netview types, a leaf package so the wasm visor
// need not import pkg/visor, which does not compile there.
type NetworkViewEntry = netview.Entry

// networkViewCacheTTL is the freshness window of the combined fetch, with NetworkViewRefresh
// for an immediate sample.
const networkViewCacheTTL = 5 * time.Minute

type networkViewCache struct {
	mu       sync.Mutex
	cachedAt time.Time
	response *visorapi.NetworkViewResponse
}

var networkViewCacheInstance = &networkViewCache{}

// NetworkView returns the cached SD/TPD/UT view. The error is reserved, and partial fetches
// give partial tables.
func (v *Visor) NetworkView() (*visorapi.NetworkViewResponse, error) {
	return v.networkView(false)
}

// NetworkViewRefresh forces re-aggregation regardless of cache age.
// Used by the UI's manual-refresh button.
func (v *Visor) NetworkViewRefresh() (*visorapi.NetworkViewResponse, error) {
	return v.networkView(true)
}

func (v *Visor) networkView(forceRefresh bool) (*visorapi.NetworkViewResponse, error) {
	networkViewCacheInstance.mu.Lock()
	defer networkViewCacheInstance.mu.Unlock()

	if !forceRefresh && networkViewCacheInstance.response != nil &&
		time.Since(networkViewCacheInstance.cachedAt) < networkViewCacheTTL {
		return networkViewCacheInstance.response, nil
	}

	resp := v.computeNetworkView()
	networkViewCacheInstance.response = resp
	networkViewCacheInstance.cachedAt = time.Now()
	return resp, nil
}

// computeNetworkView aggregates SD, TPD and UT by PK, treating a failed source as empty.
func (v *Visor) computeNetworkView() *visorapi.NetworkViewResponse {
	return netview.Compute(v.networkViewFetch)
}

// networkViewFetch is FetchServiceData with the per-key counts served from
// TPD's per-key CXO feed (~38 KB) when it has them, and over HTTP otherwise.
func (v *Visor) networkViewFetch(service, path string) ([]byte, error) {
	if service == "tpd" && path == "/all-transports/per-key-stats" {
		if body, _, err := v.FetchTPDPerKeyCXO(); err == nil {
			return body, nil
		}
	}
	return v.FetchServiceData(service, path)
}
