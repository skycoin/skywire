// Package api pkg/dmsg/discovery/api/ratelimit.go c3-net-discovery
//
// Per-client rate limit keyed on the authenticated dmsg PK, so it must run before chi's
// RealIP. It fails open for clearnet IPs, which may share a proxy.
package api

import (
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	// rlPerRemoteRPS and rlPerRemoteBurst limit one client PK, far above real usage but enough
	// to stop a busy loop.
	rlPerRemoteRPS   = 100
	rlPerRemoteBurst = 200
	// Stale limiters are swept so the map can't grow without bound across the
	// service's lifetime (the incident saw a huge number of distinct clients).
	rlEntryTTL      = 10 * time.Minute
	rlSweepInterval = 5 * time.Minute
)

type rlEntry struct {
	lim  *rate.Limiter
	seen time.Time
}

// remoteRateLimiter is a per-key token-bucket limiter with TTL eviction.
type remoteRateLimiter struct {
	mu sync.Mutex
	m  map[string]*rlEntry
}

func newRemoteRateLimiter() *remoteRateLimiter {
	rl := &remoteRateLimiter{m: make(map[string]*rlEntry)}
	go rl.sweepLoop()
	return rl
}

func (rl *remoteRateLimiter) sweepLoop() {
	t := time.NewTicker(rlSweepInterval)
	defer t.Stop()
	for range t.C {
		cutoff := time.Now().Add(-rlEntryTTL)
		rl.mu.Lock()
		for k, e := range rl.m {
			if e.seen.Before(cutoff) {
				delete(rl.m, k)
			}
		}
		rl.mu.Unlock()
	}
}

func (rl *remoteRateLimiter) allow(key string) bool {
	rl.mu.Lock()
	e := rl.m[key]
	if e == nil {
		e = &rlEntry{lim: rate.NewLimiter(rlPerRemoteRPS, rlPerRemoteBurst)}
		rl.m[key] = e
	}
	e.seen = time.Now()
	rl.mu.Unlock()
	return e.lim.Allow()
}

// middleware throttles requests per remote dmsg PK. Non-dmsg callers (clearnet)
// are passed through untouched.
func (rl *remoteRateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key := dmsgRemoteKey(r.RemoteAddr); key != "" && !rl.allow(key) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// dmsgRemoteKey returns the dmsg public key from a RemoteAddr ("PK:port"), or
// "" if it isn't a dmsg PK — so only dmsg clients are rate-limited here.
func dmsgRemoteKey(remoteAddr string) string {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	if len(host) == 66 && isHexStr(host) {
		return host
	}
	return ""
}

func isHexStr(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
