// Package visor pkg/visor/api_all_transports.go c3-vis-core
// Reads TPD's CXO all-transports snapshot and returns the raw JSON. It acquires the tab on
// each call, which ref counting and close grace keep cheap.
package visor

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrTPDAllTransportsNotReady means the CXO subscriber has nothing for the path yet (no
// manager, no PK or not synced).
var ErrTPDAllTransportsNotReady = errors.New("tpd all-transports: cxo cache miss")

// FetchAllTransportsCXO returns TPD's routing feed transport list as JSON, without
// self-loops. On a cold feed it waits up to wait for the first sync.
func (v *Visor) FetchAllTransportsCXO(ctx context.Context, _ bool, wait time.Duration) ([]byte, error) {
	mgr := v.CXOSubMgr()
	if mgr == nil {
		return nil, ErrTPDAllTransportsNotReady
	}
	// Pin like route calculation does: the first fill of this feed can outlast
	// one request, and a per-request subscription restarts it every time.
	v.routingPinOnce.Do(func() { mgr.Pin(FeedTPDRouting) })
	mgr.AcquireFor(TabCLITransports)
	defer mgr.ReleaseFor(TabCLITransports)
	mgr.WaitForFirstSync(ctx, FeedTPDRouting, wait)

	entries, ok := routingTransports(mgr)
	if !ok {
		return nil, ErrTPDAllTransportsNotReady
	}
	return json.Marshal(entries)
}
