// Package visor pkg/visor/dmsg_servers_cache.go c3-vis-core
// Persists dmsg server entries from discovery, preferred over skywire.json's stale addresses
// at startup. Failed refreshes keep the old cache.
package visor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
)

// DmsgServersCache is a thread-safe map of dmsg-server PK → entry,
// optionally backed by a JSON file on disk.
type DmsgServersCache struct {
	mu       sync.RWMutex
	entries  map[cipher.PubKey]*dmsgdisc.Entry
	filePath string // empty means in-memory only
}

// NewDmsgServersCache loads filePath if it exists, or is in memory only if empty.
func NewDmsgServersCache(filePath string) *DmsgServersCache {
	c := &DmsgServersCache{
		entries:  make(map[cipher.PubKey]*dmsgdisc.Entry),
		filePath: filePath,
	}
	if filePath != "" {
		_ = c.load() //nolint:errcheck,gosec // missing file or unreadable cache -> start empty
	}
	return c
}

// Set replaces the entry for one PK and saves to disk.
func (c *DmsgServersCache) Set(e *dmsgdisc.Entry) error {
	if e == nil || e.Server == nil || e.Server.Address == "" {
		return fmt.Errorf("dmsg-servers cache: invalid entry")
	}
	c.mu.Lock()
	c.entries[e.Static] = e
	c.mu.Unlock()
	return c.save()
}

// Replace swaps in a complete list and saves, dropping entries without an address. An empty
// list is a no-op.
func (c *DmsgServersCache) Replace(es []*dmsgdisc.Entry) error {
	if len(es) == 0 {
		return nil
	}
	fresh := make(map[cipher.PubKey]*dmsgdisc.Entry, len(es))
	for _, e := range es {
		if e == nil || e.Server == nil || e.Server.Address == "" {
			continue
		}
		fresh[e.Static] = e
	}
	if len(fresh) == 0 {
		return nil
	}
	c.mu.Lock()
	c.entries = fresh
	c.mu.Unlock()
	return c.save()
}

// All returns a copy of the cached entries as a slice.
func (c *DmsgServersCache) All() []*dmsgdisc.Entry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]*dmsgdisc.Entry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e)
	}
	return out
}

// MergePreferringCache merges cache and configured entries by PK, preferring the cache, so
// restarts use the last learned address.
func (c *DmsgServersCache) MergePreferringCache(configured []*dmsgdisc.Entry) []*dmsgdisc.Entry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]*dmsgdisc.Entry, 0, len(configured)+len(c.entries))
	seen := make(map[cipher.PubKey]bool, len(configured))
	for _, e := range configured {
		if e == nil {
			continue
		}
		if cached, ok := c.entries[e.Static]; ok {
			out = append(out, cached)
		} else {
			out = append(out, e)
		}
		seen[e.Static] = true
	}
	for pk, e := range c.entries {
		if !seen[pk] {
			out = append(out, e)
		}
	}
	return out
}

func (c *DmsgServersCache) save() error {
	if c.filePath == "" {
		return nil
	}
	c.mu.RLock()
	data, err := json.MarshalIndent(c.entries, "", "  ")
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.filePath), 0o750); err != nil { //nolint:gosec
		return err
	}
	return os.WriteFile(c.filePath, data, 0o600)
}

func (c *DmsgServersCache) load() error {
	data, err := os.ReadFile(c.filePath) //nolint:gosec
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return json.Unmarshal(data, &c.entries)
}
