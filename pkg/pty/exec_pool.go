// Package pty pkg/pty/exec_pool.go c3-vis-pty
// Reuses one-shot Exec sessions, which cost 10-15s to set up. A failed Exec retires the
// session, and execMu is never held across Close, a slow RPC that would stall all peers.
package pty

import (
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// execSessionTTL bounds how long an idle pooled session is kept. Retiring a session on a
// failed Exec is the real safeguard against dead streams.
const execSessionTTL = 90 * time.Second

// execSession is the slice of *PtyClient the pool needs. An interface so the
// pool is unit-testable without a live dmsg stream + RPC handshake.
type execSession interface {
	Exec(req *CommandExecReq) (*CommandExecResult, error)
	Close() error
}

// execKey identifies a pooled session. It includes the dialer so that dmsg and skynet
// sessions to one peer stay separate.
type execKey struct {
	pk     cipher.PubKey
	port   uint16
	dialer string
}

type pooledExec struct {
	sess     execSession
	refs     int
	lastUsed time.Time
	dead     bool
}

// acquireExec returns a usable pooled session with refs raised, or nil. The caller of a
// non-nil result must call releaseExec exactly once.
func (h *Host) acquireExec(key execKey) *pooledExec {
	h.execMu.Lock()
	pe := h.execPool[key]
	if pe == nil || pe.dead {
		h.execMu.Unlock()
		return nil
	}
	if pe.refs == 0 && time.Since(pe.lastUsed) > execSessionTTL {
		stale := h.retireLocked(key, pe) // idle too long → force a fresh dial
		h.execMu.Unlock()
		if stale != nil {
			_ = stale.Close() //nolint:errcheck,gosec
		}
		return nil
	}
	pe.refs++
	pe.lastUsed = time.Now()
	h.execMu.Unlock()
	return pe
}

// releaseExec returns a session after an Exec. A non-nil execErr is an RPC failure, not a
// non-zero exit, and retires the session.
func (h *Host) releaseExec(key execKey, pe *pooledExec, execErr error) {
	h.execMu.Lock()
	pe.refs--
	pe.lastUsed = time.Now()
	var toClose execSession
	switch {
	case execErr != nil && !pe.dead:
		toClose = h.retireLocked(key, pe)
	case pe.dead && pe.refs == 0:
		// A concurrent Exec retired it while we were in flight; close once
		// we're the last one out.
		toClose = pe.sess
	}
	h.execMu.Unlock()
	if toClose != nil {
		_ = toClose.Close() //nolint:errcheck,gosec
	}
}

// retireLocked unmaps pe and returns the session to Close after unlocking execMu, or nil if
// an Exec is in flight. The caller holds execMu.
func (h *Host) retireLocked(key execKey, pe *pooledExec) execSession {
	pe.dead = true
	if h.execPool[key] == pe {
		delete(h.execPool, key)
	}
	if pe.refs == 0 {
		return pe.sess
	}
	return nil
}

// cacheExec stores a new session and retires idle ones. The first writer for a key wins, and
// all Close calls happen after unlocking.
func (h *Host) cacheExec(key execKey, sess execSession) {
	h.execMu.Lock()
	var toClose []execSession
	for k, pe := range h.execPool {
		if pe.refs == 0 && time.Since(pe.lastUsed) > execSessionTTL {
			if stale := h.retireLocked(k, pe); stale != nil {
				toClose = append(toClose, stale)
			}
		}
	}
	if existing := h.execPool[key]; existing != nil && !existing.dead {
		toClose = append(toClose, sess) // lost the race; don't leak ours
	} else {
		if h.execPool == nil {
			h.execPool = make(map[execKey]*pooledExec)
		}
		h.execPool[key] = &pooledExec{sess: sess, lastUsed: time.Now()}
	}
	h.execMu.Unlock()
	for _, s := range toClose {
		_ = s.Close() //nolint:errcheck,gosec
	}
}

// execGrace is how long past the command's own timeout an Exec waits for
// its reply before the session counts as dead. A var so tests can shorten it.
var execGrace = 15 * time.Second

var errExecStalled = errors.New("dmsgpty: no reply from the remote within the command's timeout; session dropped")

// execWithin runs Exec but gives up on a session that never answers, since a stream that
// died without an error would block it forever.
func execWithin(sess execSession, req *CommandExecReq) (*CommandExecResult, error) {
	d := time.Duration(req.TimeoutMS) * time.Millisecond
	if d <= 0 {
		d = execDefaultTimeout
	}
	type result struct {
		resp *CommandExecResult
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		resp, err := sess.Exec(req)
		ch <- result{resp, err}
	}()
	t := time.NewTimer(d + execGrace)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.resp, r.err
	case <-t.C:
		return nil, errExecStalled
	}
}
