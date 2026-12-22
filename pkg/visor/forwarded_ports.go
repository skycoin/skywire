// Package visor pkg/visor/forwarded_ports.go c3-vis-core
//
// ForwardedPorts manages the set of ports that are accessible over
// skynet and/or DMSG, with per-port metadata (label, description,
// visibility on the landing page, PK whitelist).
package visor

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ForwardedPorts is a thread-safe collection of forwarded port definitions.
type ForwardedPorts struct {
	mu       sync.RWMutex
	ports    map[int]*visorapi.ForwardedPort
	filePath string // persistence path; empty = in-memory only
}

// NewForwardedPorts creates a new ForwardedPorts store.
// If filePath is non-empty, the store loads from and saves to that file.
func NewForwardedPorts(filePath string) *ForwardedPorts {
	fp := &ForwardedPorts{
		ports:    make(map[int]*visorapi.ForwardedPort),
		filePath: filePath,
	}
	if filePath != "" {
		fp.load() //nolint:errcheck,gosec
	}
	return fp
}

// Register adds or updates a forwarded port. Saves to disk if configured.
func (fp *ForwardedPorts) Register(p visorapi.ForwardedPort) error {
	if p.Port < 1 || p.Port > 65535 {
		return fmt.Errorf("invalid port %d", p.Port)
	}
	if p.ModelKeyFile != "" && len(p.Whitelist) == 0 {
		return errModelKeyNoWhitelist
	}
	p.Peers = nil
	fp.mu.Lock()
	fp.ports[p.Port] = &p
	fp.mu.Unlock()
	return fp.save()
}

// Deregister removes a forwarded port.
func (fp *ForwardedPorts) Deregister(port int) error {
	fp.mu.Lock()
	delete(fp.ports, port)
	fp.mu.Unlock()
	return fp.save()
}

// Get returns a copy of a single port definition, or nil.
func (fp *ForwardedPorts) Get(port int) *visorapi.ForwardedPort {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	p, ok := fp.ports[port]
	if !ok {
		return nil
	}
	cp := *p
	return &cp
}

// List returns all forwarded ports, sorted by port number.
func (fp *ForwardedPorts) List() []visorapi.ForwardedPort {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	out := make([]visorapi.ForwardedPort, 0, len(fp.ports))
	for _, p := range fp.ports {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b visorapi.ForwardedPort) int {
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// LandingPagePorts returns ports visible on the landing page, sorted.
func (fp *ForwardedPorts) LandingPagePorts() []visorapi.ForwardedPort {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	var out []visorapi.ForwardedPort
	for _, p := range fp.ports {
		if p.ShowOnLanding {
			out = append(out, *p)
		}
	}
	slices.SortFunc(out, func(a, b visorapi.ForwardedPort) int {
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// SkynetAllowed checks if the given port is forwarded over skynet.
func (fp *ForwardedPorts) SkynetAllowed(port int) bool {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	p, ok := fp.ports[port]
	return ok && p.Skynet
}

// DMSGAllowed checks if the given port is forwarded over DMSG.
func (fp *ForwardedPorts) DMSGAllowed(port int) bool {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	p, ok := fp.ports[port]
	return ok && p.DMSG
}

// Whitelisted checks if the given PK is allowed to access the port.
// Returns true if the whitelist is empty (open to all) or the PK is in the list.
func (fp *ForwardedPorts) Whitelisted(port int, pk cipher.PubKey) bool {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	p, ok := fp.ports[port]
	if !ok {
		return false
	}
	if len(p.Whitelist) == 0 {
		return true // open to all
	}
	return slices.Contains(p.Whitelist, pk)
}

// AllSkynetPorts returns port numbers that are forwarded over skynet.
// Used by the old allowed-ports check in the sky-forwarding server.
func (fp *ForwardedPorts) AllSkynetPorts() []int {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	var out []int
	for port, p := range fp.ports {
		if p.Skynet {
			out = append(out, port)
		}
	}
	slices.Sort(out)
	return out
}

// LandingPageEntries returns entries for the log server landing page.
// Satisfies logserver.ForwardedPortLister.
func (fp *ForwardedPorts) LandingPageEntries() []logserver.ForwardedPortEntry {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	var out []logserver.ForwardedPortEntry
	for _, p := range fp.ports {
		if p.ShowOnLanding {
			out = append(out, logserver.ForwardedPortEntry{
				Port:        p.Port,
				Label:       p.Label,
				Description: p.Description,
			})
		}
	}
	slices.SortFunc(out, func(a, b logserver.ForwardedPortEntry) int {
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// PortWhitelist returns the PK whitelist for a given port.
// An empty slice means the port is accessible to everyone.
// Satisfies logserver.ForwardedPortLister.
func (fp *ForwardedPorts) PortWhitelist(port int) []cipher.PubKey {
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	p, ok := fp.ports[port]
	if !ok {
		return nil
	}
	return p.Whitelist
}

func (fp *ForwardedPorts) save() error {
	if fp.filePath == "" {
		return nil
	}
	fp.mu.RLock()
	data, err := json.MarshalIndent(fp.ports, "", "  ")
	fp.mu.RUnlock()
	if err != nil {
		return err
	}
	dir := filepath.Dir(fp.filePath)
	if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec
		return err
	}
	return os.WriteFile(fp.filePath, data, 0o600)
}

func (fp *ForwardedPorts) load() error {
	data, err := os.ReadFile(fp.filePath) //nolint:gosec
	if err != nil {
		return err // file doesn't exist yet — fine
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return json.Unmarshal(data, &fp.ports)
}
