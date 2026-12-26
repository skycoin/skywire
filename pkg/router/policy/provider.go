// Package policy pkg/router/policy/provider.go c2-net-routing
//
// The data interface behind the geo, transports and peers modules, wired to visor state in
// production and faked in tests.
package policy

import (
	"sync"
)

// Provider supplies visor state to scripts. Calls are memoized per Decide and must be quick,
// so pre-cache any I/O.
type Provider interface {
	// Geo returns the peer's ISO-3166 country code, or "??".
	Geo(pk string) string

	// Latency returns the recent RTT in ms. Zero means unknown, not fast.
	Latency(pk string) int

	// Kind returns the transport type of the latest connection to pk, or "".
	Kind(pk string) string

	// Trusted reports whether pk is in the operator's trust list.
	Trusted(pk string) bool

	// Hypervisor reports whether pk is one of the visor's hypervisors.
	Hypervisor(pk string) bool

	// Connected reports whether a live transport to pk exists, which policies reuse to skip the
	// cost of a new one.
	Connected(pk string) bool
}

// NopProvider returns a Provider that knows nothing, the default.
func NopProvider() Provider { return nopProvider{} }

type nopProvider struct{}

func (nopProvider) Geo(string) string      { return "??" }
func (nopProvider) Latency(string) int     { return 0 }
func (nopProvider) Kind(string) string     { return "" }
func (nopProvider) Trusted(string) bool    { return false }
func (nopProvider) Hypervisor(string) bool { return false }
func (nopProvider) Connected(string) bool  { return false }

// FakeProvider is a test helper. Construct via NewFakeProvider
// with the visor state the test wants to simulate.
type FakeProvider struct {
	mu           sync.RWMutex
	geo          map[string]string
	latency      map[string]int
	kind         map[string]string
	trusted      map[string]bool
	hypervisors  map[string]bool
	hasTransport map[string]bool
}

// NewFakeProvider returns an empty FakeProvider. Tests call the
// Set* methods to populate it before passing to the Evaluator.
func NewFakeProvider() *FakeProvider {
	return &FakeProvider{
		geo:          map[string]string{},
		latency:      map[string]int{},
		kind:         map[string]string{},
		trusted:      map[string]bool{},
		hypervisors:  map[string]bool{},
		hasTransport: map[string]bool{},
	}
}

// SetGeo sets the country code for a peer PK.
func (p *FakeProvider) SetGeo(pk, country string) *FakeProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.geo[pk] = country
	return p
}

// SetLatency sets the cached latency for a peer PK.
func (p *FakeProvider) SetLatency(pk string, ms int) *FakeProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latency[pk] = ms
	return p
}

// SetKind sets the transport family for a peer PK.
func (p *FakeProvider) SetKind(pk, kind string) *FakeProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kind[pk] = kind
	return p
}

// SetTrusted marks a peer as trusted.
func (p *FakeProvider) SetTrusted(pk string) *FakeProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.trusted[pk] = true
	return p
}

// SetHypervisor marks a peer as a configured hypervisor.
func (p *FakeProvider) SetHypervisor(pk string) *FakeProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hypervisors[pk] = true
	return p
}

// SetHasTransport marks a peer as one the visor already holds a
// live transport to.
func (p *FakeProvider) SetHasTransport(pk string) *FakeProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hasTransport[pk] = true
	return p
}

// Geo implements Provider.
func (p *FakeProvider) Geo(pk string) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if v, ok := p.geo[pk]; ok {
		return v
	}
	return "??"
}

// Latency implements Provider.
func (p *FakeProvider) Latency(pk string) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.latency[pk]
}

// Kind implements Provider.
func (p *FakeProvider) Kind(pk string) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.kind[pk]
}

// Trusted implements Provider.
func (p *FakeProvider) Trusted(pk string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.trusted[pk]
}

// Hypervisor implements Provider.
func (p *FakeProvider) Hypervisor(pk string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.hypervisors[pk]
}

// Connected implements Provider.
func (p *FakeProvider) Connected(pk string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.hasTransport[pk]
}
