// Package preset pkg/router/policy/preset/engines.go c2-net-routing
package preset

import "strconv"

// engineIdleCalls is how many For calls a group may go without ticking before its controller
// is dropped as closed.
const engineIdleCalls = 4096

// Engines keeps one Engine per route group, since groups share transport IDs and would mix
// state. Not safe for concurrent use.
type Engines struct {
	byGroup map[string]*groupEngine
	calls   uint64
}

type groupEngine struct {
	e        *Engine
	lastCall uint64
}

// For returns the group's Engine, creating it on first use. An empty group gets one shared
// Engine.
func (s *Engines) For(group string) *Engine {
	if s.byGroup == nil {
		s.byGroup = make(map[string]*groupEngine)
	}
	s.calls++
	g, ok := s.byGroup[group]
	if !ok {
		g = &groupEngine{e: New()}
		s.byGroup[group] = g
	}
	g.lastCall = s.calls
	if s.calls%256 == 0 {
		for k, v := range s.byGroup {
			if s.calls-v.lastCall > engineIdleCalls {
				delete(s.byGroup, k)
			}
		}
	}
	return g.e
}

// Len reports how many route groups currently hold a controller.
func (s *Engines) Len() int { return len(s.byGroup) }

// GroupKey names a group by peer, remote port and local port. A zero local port yields "",
// the shared key.
func GroupKey(peerPK string, port, localPort uint16) string {
	if localPort == 0 {
		return ""
	}
	return peerPK + "|" + strconv.Itoa(int(port)) + "|" + strconv.Itoa(int(localPort))
}
