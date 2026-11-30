// Package api pkg/deployment/ar/api/sudph_session_ends.go c3-net-discovery
//
// Why sudph control sessions end and how long they lived, for the charts page.
// A visor that keeps its session has no reason to reconnect, and every new
// session can carry a new NAT-mapped address, so the end reasons and ages say
// whether reconnects come from visors, from the network or from this side.
package api

import (
	"errors"
	"net"
	"os"
	"sync/atomic"
	"time"
)

// Series key prefixes for sudph session ends, ages at end, and loop stalls.
const (
	chartSUDPHEnd   = "sudph.end."
	chartSUDPHAge   = "sudph.age."
	chartSUDPHStall = "sudph.stall."
)

// Reasons a sudph control session ended.
const (
	sudphEndReadTimeout     = "no packet for 3 min"
	sudphEndReadError       = "read error"
	sudphEndEchoFailed      = "heartbeat echo failed"
	sudphEndLookupFailed    = "lookup reply failed"
	sudphEndDelBind         = "visor unbound"
	sudphEndBadRegister     = "bad registration"
	sudphEndBindFailed      = "store write failed"
	sudphEndReplacedSameIP  = "replaced, same IP"
	sudphEndReplacedOtherIP = "replaced, other IP"
)

// sudphStallAfter is how long handling one packet may hold a session's loop
// before it counts as a stall. The visor gives up after 40 s without an echo.
const sudphStallAfter = 5 * time.Second

// sudphSessionLife is one session's start and, once known, why it ended.
type sudphSessionLife struct {
	start  time.Time
	ip     string
	reason atomic.Pointer[string]
}

func newSUDPHSessionLife(remoteAddr string) *sudphSessionLife {
	ip := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		ip = h
	}
	return &sudphSessionLife{start: time.Now(), ip: ip}
}

// setReason records why the session ended. The first reason wins, so a
// session closed because it was replaced is not also counted as a read error.
func (l *sudphSessionLife) setReason(reason string) {
	l.reason.CompareAndSwap(nil, &reason)
}

// sudphReadEndReason names a failed read: a deadline that passed, or anything else.
func sudphReadEndReason(err error) string {
	var ne net.Error
	if errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return sudphEndReadTimeout
	}
	return sudphEndReadError
}

// sudphAgeBucket names the age range a session ended in.
func sudphAgeBucket(age time.Duration) string {
	switch {
	case age < time.Minute:
		return "under 1 min"
	case age < 10*time.Minute:
		return "1 to 10 min"
	case age < time.Hour:
		return "10 to 60 min"
	case age < 6*time.Hour:
		return "1 to 6 h"
	default:
		return "over 6 h"
	}
}

// sudphSessionStart records a new session on conn. When pk already had one,
// the old session is marked replaced, by the same IP or another, before it is
// closed.
func (a *API) sudphSessionStart(conn, old net.Conn, remoteAddr string) {
	life := newSUDPHSessionLife(remoteAddr)
	if old != nil {
		if v, ok := a.sudphLives.Load(old); ok {
			prev := v.(*sudphSessionLife)
			if prev.ip == life.ip {
				prev.setReason(sudphEndReplacedSameIP)
			} else {
				prev.setReason(sudphEndReplacedOtherIP)
			}
		}
	}
	a.sudphLives.Store(conn, life)
}

// sudphSessionEnd counts the end of the session on conn, with fallback as the
// reason unless one was recorded earlier. Only the first call per conn counts.
func (a *API) sudphSessionEnd(conn net.Conn, fallback string) {
	v, ok := a.sudphLives.LoadAndDelete(conn)
	if !ok {
		return
	}
	life := v.(*sudphSessionLife)
	life.setReason(fallback)
	a.counters.add(chartSUDPHEnd + *life.reason.Load())
	a.counters.add(chartSUDPHAge + sudphAgeBucket(time.Since(life.start)))
}

// sudphCountStall counts one packet whose handling held the session loop for
// sudphStallAfter or longer. kind is what the packet was.
func (a *API) sudphCountStall(kind string, took time.Duration) {
	if took >= sudphStallAfter {
		a.counters.add(chartSUDPHStall + kind)
	}
}
