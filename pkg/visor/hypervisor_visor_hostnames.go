// Package visor pkg/visor/hypervisor_visor_hostnames.go c3-vis-core
package visor

import (
	"fmt"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// HVVisorHostnames lists the hostnames of the visors attached to this
// hypervisor, offline ones included and this visor left out. It answers from
// the summary cache and asks only the visors that are not in it yet.
func (v *Visor) HVVisorHostnames() ([]visorapi.VisorHostname, error) {
	if v.hvInstance == nil || !v.hvInstance.Enabled() {
		return nil, fmt.Errorf("hypervisor not enabled")
	}
	hv := v.hvInstance
	hv.mu.RLock()
	uncached := make(map[cipher.PubKey]visorapi.API)
	hv.summaryCacheMx.RLock()
	for pk, conn := range hv.remoteVisors {
		if _, ok := hv.summaryCache[pk]; !ok {
			uncached[pk] = conn.API
		}
	}
	hv.summaryCacheMx.RUnlock()
	hv.mu.RUnlock()

	log := logging.MustGetLogger("hv_visor_hostnames")
	var queries sync.WaitGroup
	for pk, api := range uncached {
		queries.Go(func() { hvVisorEntryFor(hv, pk, api, log, "HVVisorHostnames") })
	}
	queries.Wait()

	var out []visorapi.VisorHostname
	for _, known := range hv.snapshotKnownVisors() {
		if known.Hostname != "" && known.PK != v.conf.PK {
			out = append(out, visorapi.VisorHostname{PK: known.PK, Hostname: known.Hostname})
		}
	}
	return out, nil
}
