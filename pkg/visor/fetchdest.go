// Package visor pkg/visor/fetchdest.go c3-vis-core
package visor

import "net/http"

// fetchDest returns the browser's request destination, or "" if unknown. A service worker
// cannot pass Sec-Fetch-Dest on, so X-Vnet-Fetch-Dest is accepted too.
func fetchDest(r *http.Request) string {
	if d := r.Header.Get("Sec-Fetch-Dest"); d != "" {
		return d
	}
	return r.Header.Get("X-Vnet-Fetch-Dest")
}
