// Package visor pkg/visor/hypervisor_handlers_ui2_transports_rates.go c3-vis-core
package visor

import (
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

const (
	// transportRateMinAge keeps two requests in a row from dividing by almost no time.
	transportRateMinAge = time.Second
	// transportRateMaxAge is above the refresh period of the page. An older sample would
	// give an average, not what moves now.
	transportRateMaxAge = time.Minute
)

// transportRateTable turns the byte counters of each visor's transports into rates.
type transportRateTable struct {
	mu     sync.Mutex
	visors map[string]transportRateSample
}

type transportRateSample struct {
	at    time.Time
	moved map[string]uint64
	rates map[string]float64
}

// sample returns the bytes per second, by transport ID, since the last sample of visor pk.
// A transport without an earlier count is left out.
func (t *transportRateTable) sample(pk string, tps []*visorapi.TransportSummary, now time.Time) map[string]float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	for other, s := range t.visors {
		if now.Sub(s.at) > transportRateMaxAge {
			delete(t.visors, other)
		}
	}
	prev := t.visors[pk]
	elapsed := now.Sub(prev.at)
	if prev.moved != nil && elapsed < transportRateMinAge {
		return prev.rates
	}
	next := transportRateSample{at: now, moved: map[string]uint64{}, rates: map[string]float64{}}
	for _, tp := range tps {
		if tp == nil || tp.Log == nil || tp.Log.SentBytes == nil || tp.Log.RecvBytes == nil {
			continue
		}
		id := tp.ID.String()
		moved := atomic.LoadUint64(tp.Log.SentBytes) + atomic.LoadUint64(tp.Log.RecvBytes)
		next.moved[id] = moved
		if before, ok := prev.moved[id]; ok && moved >= before {
			next.rates[id] = float64(moved-before) / elapsed.Seconds()
		}
	}
	if t.visors == nil {
		t.visors = map[string]transportRateSample{}
	}
	t.visors[pk] = next
	return next.rates
}

// ui2HostNames are the host names of this hypervisor's visors and of its own, by key.
func (hv *Hypervisor) ui2HostNames() map[string]string {
	names := map[string]string{}
	for _, known := range hv.snapshotKnownVisors() {
		names[known.PK.Hex()] = known.Hostname
	}
	// A browser tab has no host name of its own.
	if name, err := os.Hostname(); err == nil && !ui2HypervisorWasm {
		names[hv.c.PK.Hex()] = name
	}
	return names
}
