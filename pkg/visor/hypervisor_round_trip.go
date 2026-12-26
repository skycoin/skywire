// Package visor pkg/visor/hypervisor_round_trip.go c3-vis-core
package visor

import (
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// The visor list's ping column, timed by an RPC on each visor's own connection. The dmsg
// tracker's ping is shared by visors on one relay or server.

// roundTripMinInterval keeps the sampling to at most one RPC per visor in
// this interval, however often the summary poll runs.
const roundTripMinInterval = 10 * time.Second

// roundTripTable holds the latest round trip sample per visor. The zero
// value is ready to use.
type roundTripTable struct {
	mu   sync.Mutex
	byPK map[cipher.PubKey]visorapi.RoundTripSample
}

func (t *roundTripTable) get(pk cipher.PubKey) (visorapi.RoundTripSample, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.byPK[pk]
	return s, ok
}

func (t *roundTripTable) set(pk cipher.PubKey, s visorapi.RoundTripSample) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byPK == nil {
		t.byPK = make(map[cipher.PubKey]visorapi.RoundTripSample)
	}
	t.byPK[pk] = s
}

// roundTripMeasure times one Uptime RPC, the smallest call the visor
// answers, on the visor's own connection. A failed call keeps the old sample.
func (hv *Hypervisor) roundTripMeasure(pk cipher.PubKey, api visorapi.API) {
	if api == nil {
		return
	}
	if s, ok := hv.roundTrips.get(pk); ok && time.Since(s.MeasuredAt) < roundTripMinInterval {
		return
	}
	start := time.Now()
	if _, err := api.Uptime(); err != nil {
		return
	}
	hv.roundTrips.set(pk, visorapi.RoundTripSample{RoundTrip: time.Since(start), MeasuredAt: time.Now().UTC()})
}

// roundTripAttach sets HypervisorRoundTrip from samples younger than cacheFreshWindow.
// Older ones are left off so the list shows measuring.
func (hv *Hypervisor) roundTripAttach(summaries []visorapi.Summary, now time.Time) {
	for i := range summaries {
		if summaries[i].Overview == nil {
			continue
		}
		s, ok := hv.roundTrips.get(summaries[i].Overview.PubKey)
		if !ok || now.Sub(s.MeasuredAt) >= cacheFreshWindow {
			continue
		}
		summaries[i].HypervisorRoundTrip = &s
	}
}
