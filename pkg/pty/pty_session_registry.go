// Package pty pkg/pty/pty_session_registry.go c3-vis-pty
// sessionRegistry tracks ptySessions by id for reattach. A GC reaps exited ones and those
// idle past a TTL, so abandoned shells do not leak.
package pty

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Reattach errors are returned so a reconnecting client can start a fresh session.
// ErrSessionNotFound means never created, stopped or reaped.
var (
	ErrSessionNotFound = errors.New("dmsgpty: session not found")
	ErrSessionNotOwned = errors.New("dmsgpty: session owned by a different public key")
)

// GC defaults, the idle TTL for a detached session and the sweep interval. Both are modest
// since detach is only for brief reconnects.
const (
	defaultSessionTTL    = 5 * time.Minute
	defaultSessionGCTick = 30 * time.Second
)

// newSessionID returns a short random hex id. It only needs to be unique among live
// sessions.
func newSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) //nolint:errcheck
	return hex.EncodeToString(b[:])
}

// sessionRegistry is a concurrency-safe map of live sessions by id.
type sessionRegistry struct {
	mu sync.Mutex
	m  map[string]*ptySession
}

func newSessionRegistry() *sessionRegistry {
	return &sessionRegistry{m: make(map[string]*ptySession)}
}

func (r *sessionRegistry) add(s *ptySession) {
	r.mu.Lock()
	r.m[s.id] = s
	r.mu.Unlock()
}

// get returns the live session for id, if present.
func (r *sessionRegistry) get(id string) (*ptySession, bool) {
	r.mu.Lock()
	s, ok := r.m[id]
	r.mu.Unlock()
	return s, ok
}

func (r *sessionRegistry) remove(id string) {
	r.mu.Lock()
	delete(r.m, id)
	r.mu.Unlock()
}

func (r *sessionRegistry) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.m)
}

// reap removes exited sessions and those idle for ttl, returning the count. stop() runs
// after unlocking so a slow one cannot block the registry.
func (r *sessionRegistry) reap(now time.Time, ttl time.Duration) int {
	r.mu.Lock()
	var dead []*ptySession
	for id, s := range r.m {
		if s.isClosed() || s.idleSince(now) >= ttl {
			dead = append(dead, s)
			delete(r.m, id)
		}
	}
	r.mu.Unlock()
	for _, s := range dead {
		_ = s.stop() //nolint:errcheck
	}
	return len(dead)
}

// ctxKeyRemotePK is the context key for the authenticated remote PK, so a session gateway
// can stamp the session owner.
type ctxKeyRemotePK struct{}

// withRemotePK returns a child context carrying the remote PK.
func withRemotePK(ctx context.Context, pk cipher.PubKey) context.Context {
	return context.WithValue(ctx, ctxKeyRemotePK{}, pk)
}

// remotePKFromCtx pulls the remote PK stashed by withRemotePK, or the zero PK
// when absent (e.g. the local CLI control socket, which has no peer identity).
func remotePKFromCtx(ctx context.Context) cipher.PubKey {
	if pk, ok := ctx.Value(ctxKeyRemotePK{}).(cipher.PubKey); ok {
		return pk
	}
	return cipher.PubKey{}
}
