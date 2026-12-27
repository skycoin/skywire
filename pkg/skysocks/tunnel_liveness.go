// Package skysocks pkg/skysocks/tunnel_liveness.go c4-app-proxy
//
// A tunnel is retired only on silence plus a failed probe, because a stalled local
// dataplane (pkg/router/router_forward.go) silences healthy tunnels too.
package skysocks

import (
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// sessionProbeFailWindow is how long a ping may go unanswered before it fails. NewClient
// snapshots it into Client.probeFailWindow, so tests can shrink it before constructing.
var sessionProbeFailWindow = 60 * time.Second

// probeFailWindow is the window in force: the live knob when it has been set,
// otherwise what NewClient snapshotted.
func (c *Client) probeFailWindow() time.Duration {
	if skysettings.ExplicitlySet(skysettings.TunnelProbeFailWindow) {
		return skysettings.Dur(skysettings.TunnelProbeFailWindow)
	}
	return c.probeFailWin
}

// probeLedger records what each tunnel's liveness probes have actually done.
// Owned by sessionKeepAliveLoop, so it needs no locking.
type probeLedger struct {
	sentAt  map[*yamux.Session]time.Time
	errored map[*yamux.Session]bool
}

func newProbeLedger() *probeLedger {
	return &probeLedger{
		sentAt:  make(map[*yamux.Session]time.Time),
		errored: make(map[*yamux.Session]bool),
	}
}

// sent marks a ping issued for s.
func (l *probeLedger) sent(s *yamux.Session, now time.Time) {
	l.sentAt[s] = now
	l.errored[s] = false
}

// result folds a ping's outcome in. An error is a failed probe on the spot; a
// pong clears the ledger, however late it arrives.
func (l *probeLedger) result(s *yamux.Session, ok bool) {
	if ok {
		delete(l.sentAt, s)
		l.errored[s] = false
		return
	}
	l.errored[s] = true
}

// forget drops a retired session.
func (l *probeLedger) forget(s *yamux.Session) {
	delete(l.sentAt, s)
	delete(l.errored, s)
}

// failed reports whether s has a probe that errored or is outstanding past window.
// An unprobed tunnel is not failed.
func (l *probeLedger) failed(s *yamux.Session, outstanding bool, now time.Time, window time.Duration) bool {
	if l.errored[s] {
		return true
	}
	if !outstanding {
		return false
	}
	at, ok := l.sentAt[s]
	return ok && !at.IsZero() && now.Sub(at) >= window
}
