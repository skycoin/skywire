// Package visor pkg/visor/api_ar.go c3-vis-core
package visor

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// CheckAREntry returns the transport types pk is registered for in the address resolver,
// without its IP address.
func (v *Visor) CheckAREntry(pk string) ([]string, error) {
	if v.tpM == nil {
		return nil, fmt.Errorf("transport manager not running")
	}

	var pubKey cipher.PubKey
	if err := pubKey.Set(pk); err != nil {
		return nil, fmt.Errorf("invalid public key: %w", err)
	}

	var types []string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	arClient := v.tpM.ARClient()
	if arClient == nil {
		return nil, fmt.Errorf("address resolver client not available")
	}

	// Try each transport type — only report whether the entry exists,
	// not the resolved address (privacy).
	for _, tpType := range arSelfTypes {
		_, err := arClient.Resolve(ctx, tpType, pubKey)
		if err == nil {
			types = append(types, tpType)
		}
	}

	return types, nil
}

// arSelfTypes are the transport types tracked for this visor's own AR registration. WT binds
// a certificate hash that browsers must pin.
var arSelfTypes = []string{"stcpr", "sudph", "squicr", "wt"}

// arSelfState caches this visor's AR registration, so ARSelfInfo() needs no AR round trip
// and the DHT publisher has a stable source.
type arSelfState struct {
	mu      sync.RWMutex
	entries map[string]addrresolver.VisorData // key: "stcpr" | "sudph" | "wt"
	// refreshedAt is when the last refresh completed, zero for never. Callers refresh when older
	// than arSelfMaxAge.
	refreshedAt time.Time
	refreshMu   sync.Mutex // serializes refreshes (loop + on-demand)
}

// arSelfMaxAge is how old the cached self-registration may be before a CLI
// query refreshes it first.
const arSelfMaxAge = 5 * time.Minute

func (s *arSelfState) age() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.refreshedAt.IsZero() {
		return time.Duration(1<<62 - 1)
	}
	return time.Since(s.refreshedAt)
}

func (s *arSelfState) stamp() {
	s.mu.Lock()
	s.refreshedAt = time.Now()
	s.mu.Unlock()
}

// invalidate makes the next read refresh the records first.
func (s *arSelfState) invalidate() {
	s.mu.Lock()
	s.refreshedAt = time.Time{}
	s.mu.Unlock()
}

func newARSelfState() arSelfState {
	return arSelfState{entries: make(map[string]addrresolver.VisorData)}
}

func (s *arSelfState) get(tpType string) (addrresolver.VisorData, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.entries[tpType]
	return d, ok
}

func (s *arSelfState) set(tpType string, d addrresolver.VisorData) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[tpType] = d
}

// clear drops the cached registration for one transport type. It is currently unused.
func (s *arSelfState) clear(tpType string) { //nolint:unused
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, tpType)
}

// snapshot returns a copy of the registration map. It is currently unused.
func (s *arSelfState) snapshot() map[string]addrresolver.VisorData { //nolint:unused
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]addrresolver.VisorData, len(s.entries))
	maps.Copy(out, s.entries)
	return out
}

// ARSelfInfo returns the visor's own cached AR registration. Reads the
// in-memory cache populated by the refresh loop — no HTTP round-trip.
func (v *Visor) ARSelfInfo() (*visorapi.ARSelfRegistration, error) {
	// The background loop is slow, so refresh here when the cache is older than arSelfMaxAge.
	if v.arSelf.age() > arSelfMaxAge {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		v.arSelfRefreshOnce(ctx, nil)
		cancel()
	}
	out := &visorapi.ARSelfRegistration{Queried: append([]string(nil), arSelfTypes...)}
	for _, tpType := range arSelfTypes {
		d, ok := v.arSelf.get(tpType)
		if !ok {
			continue
		}
		out.Entries = append(out.Entries, visorapi.ARSelfEntry{
			Type:         tpType,
			RemoteAddr:   d.RemoteAddr,
			RemoteAddrV6: d.RemoteAddrV6,
			Port:         d.Port,
			Addresses:    append([]string(nil), d.Addresses...),
			CertHash:     d.CertHash, // WT only; empty for the other carriers
			CertHashNext: d.CertHashNext,
		})
	}
	return out, nil
}

// arSelfRefreshLoop keeps the cached AR self-registration recent, first after a warmup and
// then every refreshEvery.
func (v *Visor) arSelfRefreshLoop(ctx context.Context, log *logging.Logger) {
	// refreshEvery is slow because frequent self-resolves by every visor load the address
	// resolver, and ARSelfInfo refreshes on demand.
	const (
		warmup       = 15 * time.Second
		refreshEvery = 15 * time.Minute
	)

	select {
	case <-ctx.Done():
		return
	case <-time.After(warmup):
	}

	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()

	for {
		v.arSelfRefreshOnce(ctx, log)

		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// arSelfRefreshOnce updates the cache from AR, keeping the old entry on a failed Resolve.
func (v *Visor) arSelfRefreshOnce(ctx context.Context, _ *logging.Logger) {
	if v.tpM == nil {
		return
	}
	arClient := v.tpM.ARClient()
	if arClient == nil {
		return
	}
	v.arSelf.refreshMu.Lock()
	defer v.arSelf.refreshMu.Unlock()
	defer v.arSelf.stamp()

	for _, tpType := range arSelfTypes {
		rctx, rcancel := context.WithTimeout(ctx, 10*time.Second)
		data, err := arClient.Resolve(rctx, tpType, v.conf.PK)
		rcancel()
		if err != nil {
			// Keep the last value on "not found", so one failed poll does not flicker the CLI display.
			continue
		}
		v.arSelf.set(tpType, data)
	}
}
