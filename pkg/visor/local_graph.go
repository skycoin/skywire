// Package visor pkg/visor/local_graph.go c3-vis-core
// A local graph source gives transport entries beyond our own and TPD's, today the
// hypervisor's attached visors (#4750), so routes need no TPD or route-finder query.
package visor

import (
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
)

// LocalGraphSource returns transport entries and a version time that advances only when the
// set changes, so caches keyed on it rebuild only then.
type LocalGraphSource func() ([]*transport.Entry, time.Time)

// SetLocalGraphSource installs (or with nil, removes) the local graph source.
func (v *Visor) SetLocalGraphSource(src LocalGraphSource) {
	v.localGraphMu.Lock()
	v.localGraph = src
	v.localGraphMu.Unlock()
}

// localGraphEntries returns the source's entries and version, or nil and a
// zero time when no source is installed.
func (v *Visor) localGraphEntries() ([]*transport.Entry, time.Time) {
	if v == nil {
		return nil, time.Time{}
	}
	v.localGraphMu.RLock()
	src := v.localGraph
	v.localGraphMu.RUnlock()
	if src == nil {
		return nil, time.Time{}
	}
	return src()
}

// localGraphHasPeer reports whether pk is an edge of any local-graph entry —
// the router's cue to try a local route before asking the route finder.
func (v *Visor) localGraphHasPeer(pk cipher.PubKey) bool {
	entries, _ := v.localGraphEntries()
	for _, e := range entries {
		if e != nil && (e.Edges[0] == pk || e.Edges[1] == pk) {
			return true
		}
	}
	return false
}

// mergeTransportEntries appends extra entries with new IDs. Base wins on duplicates, since
// the TPD view carries label and QoS data.
func mergeTransportEntries(base, extra []*transport.Entry) []*transport.Entry {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[uuid.UUID]struct{}, len(base))
	for _, e := range base {
		if e != nil {
			seen[e.ID] = struct{}{}
		}
	}
	out := base
	for _, e := range extra {
		if e == nil {
			continue
		}
		if _, dup := seen[e.ID]; dup {
			continue
		}
		seen[e.ID] = struct{}{}
		out = append(out, e)
	}
	return out
}

// laterTime returns the later of a and b.
func laterTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
