// Package visorapi pkg/visor/visorapi/local.go c3-vis-core
package visorapi

import (
	"sync"
)

// The visor of this process, published so in-process apps use its API without dialing
// cli_addr, which is empty on Android. External apps still dial.

var (
	localAPIMu sync.RWMutex
	localAPIv  API
	// localAPIGen counts registrations and clears, so a caller holding a
	// LocalAPI value can tell that the visor it points at has gone.
	localAPIGen uint64
)

// RegisterLocalAPI publishes api as this process's visor, replacing any earlier one.
func RegisterLocalAPI(api API) {
	localAPIMu.Lock()
	defer localAPIMu.Unlock()
	localAPIv = api
	localAPIGen++
}

// UnregisterLocalAPI clears the registration only if it still holds api, so a slow shutdown
// cannot remove a replacement visor.
func UnregisterLocalAPI(api API) {
	localAPIMu.Lock()
	defer localAPIMu.Unlock()
	if localAPIv == api {
		localAPIv = nil
		localAPIGen++
	}
}

// LocalAPI returns the visor in this process, or nil if the caller must dial the RPC. Its
// Close is a no-op, so redialing callers do not shut the process down.
func LocalAPI() API {
	localAPIMu.RLock()
	defer localAPIMu.RUnlock()
	if localAPIv == nil {
		return nil
	}
	return localAPIConn{localAPIv}
}

// localAPIConn gives the visor the lifecycle an RPC client has: every call is
// forwarded, except Close, which must not reach it.
type localAPIConn struct{ API }

// Close reports success without touching the visor.
func (localAPIConn) Close() error { return nil }

// LocalAPIGeneration changes every time a visor in this process registers
// or clears its registration. Zero means none ever has.
func LocalAPIGeneration() uint64 {
	localAPIMu.RLock()
	defer localAPIMu.RUnlock()
	return localAPIGen
}
