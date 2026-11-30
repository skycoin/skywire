// Package addrresolver pkg/transport/network/addrresolver/sudph_control_stats.go c2-net-transport
//
// Counts of this visor's sudph control sessions with the address resolver,
// and why each one ended, for `visor state --select diag`.
package addrresolver

import (
	"errors"
	"maps"
	"net"
	"os"
	"sync"
	"time"
)

// Reasons this visor ended a sudph control session.
const (
	sudphEndNoEcho          = "no heartbeat echo for 40 s"
	sudphEndReadError       = "read error"
	sudphEndHeartbeatFailed = "heartbeat write failed"
	sudphEndReRegFailed     = "re-register write failed"
)

// SUDPHControlStats counts this visor's sudph control sessions with the
// address resolver and says why they ended.
type SUDPHControlStats struct {
	// Sessions is control sessions opened, the first one included.
	Sessions uint64
	// ConnectFailures is attempts to open one that failed.
	ConnectFailures uint64
	// Ends counts ended sessions by reason.
	Ends map[string]uint64
	// LastEnd and LastEndAt are the most recent end and when it happened.
	LastEnd   string
	LastEndAt time.Time
	// LastSessionAge is how long the session that ended last had lived, and
	// CurrentSessionAge how long the open one has, or zero when none is open.
	LastSessionAge    time.Duration
	CurrentSessionAge time.Duration
}

// SUDPHControlReporter is an address resolver client that keeps
// SUDPHControlStats.
type SUDPHControlReporter interface {
	SUDPHControlStats() SUDPHControlStats
}

type sudphControlCounters struct {
	mu              sync.Mutex
	sessions        uint64
	connectFailures uint64
	ends            map[string]uint64
	lastEnd         string
	lastEndAt       time.Time
	lastSessionAge  time.Duration
	openedAt        time.Time
}

func (s *sudphControlCounters) opened() {
	s.mu.Lock()
	s.sessions++
	s.openedAt = time.Now()
	s.mu.Unlock()
}

func (s *sudphControlCounters) connectFailed() {
	s.mu.Lock()
	s.connectFailures++
	s.mu.Unlock()
}

func (s *sudphControlCounters) ended(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ends == nil {
		s.ends = map[string]uint64{}
	}
	s.ends[reason]++
	s.lastEnd = reason
	s.lastEndAt = time.Now()
	if !s.openedAt.IsZero() {
		s.lastSessionAge = s.lastEndAt.Sub(s.openedAt)
	}
	s.openedAt = time.Time{}
}

func (s *sudphControlCounters) snapshot() SUDPHControlStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := SUDPHControlStats{
		Sessions:        s.sessions,
		ConnectFailures: s.connectFailures,
		Ends:            maps.Clone(s.ends),
		LastEnd:         s.lastEnd,
		LastEndAt:       s.lastEndAt,
		LastSessionAge:  s.lastSessionAge,
	}
	if !s.openedAt.IsZero() {
		out.CurrentSessionAge = time.Since(s.openedAt)
	}
	return out
}

// SUDPHControlStats reports this client's sudph control sessions.
func (c *httpClient) SUDPHControlStats() SUDPHControlStats { return c.sudphStats.snapshot() }

// sudphReadEndReason names a failed read of the control session: the echo
// deadline passing, or anything else.
func sudphReadEndReason(err error) string {
	var ne net.Error
	if errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return sudphEndNoEcho
	}
	return sudphEndReadError
}
