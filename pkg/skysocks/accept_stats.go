// Package skysocks pkg/skysocks/accept_stats.go c4-app-proxy
//
// Counters for the SOCKS accept path before a stream is tracked, so connections that die
// there are not invisible.
package skysocks

import (
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/proxystatus"
)

// acceptStats counts accept path outcomes. Fields are atomic because connection goroutines
// and the status snapshot share them.
type acceptStats struct {
	accepted atomic.Uint64
	pickNil  atomic.Uint64
	openErr  atomic.Uint64
	opened   atomic.Uint64
	// maxOpenNanos is the longest a single Open took, which shows whether opens are slow.
	maxOpenNanos atomic.Int64
	lastOpenErr  atomic.Value // string
}

// observeOpen records one completed Open attempt.
func (a *acceptStats) observeOpen(d time.Duration, err error) {
	if n := d.Nanoseconds(); n > 0 {
		for {
			prev := a.maxOpenNanos.Load()
			if n <= prev || a.maxOpenNanos.CompareAndSwap(prev, n) {
				break
			}
		}
	}
	if err != nil {
		a.openErr.Add(1)
		a.lastOpenErr.Store(err.Error())
		return
	}
	a.opened.Add(1)
}

// snapshot returns the counters, or nil before anything is accepted so an idle proxy shows
// no section.
func (a *acceptStats) snapshot() *proxystatus.Accept {
	accepted := a.accepted.Load()
	if accepted == 0 {
		return nil
	}
	out := &proxystatus.Accept{
		Accepted:    accepted,
		NoTunnel:    a.pickNil.Load(),
		OpenFailed:  a.openErr.Load(),
		Opened:      a.opened.Load(),
		MaxOpenMS:   float64(a.maxOpenNanos.Load()) / float64(time.Millisecond),
		LastOpenErr: "",
	}
	if s, ok := a.lastOpenErr.Load().(string); ok {
		out.LastOpenErr = s
	}
	return out
}
