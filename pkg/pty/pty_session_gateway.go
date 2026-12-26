// Package pty pkg/pty/pty_session_gateway.go c3-vis-pty
// sessionPtyGateway is LocalPtyGateway for persistent sessions, with the same RPC methods.
// The host calls detach on teardown, not Stop, so the shell survives.
package pty

import (
	"fmt"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
)

// sessionPtyGateway implements PtyGateway backed by a persistent ptySession.
type sessionPtyGateway struct {
	h     *Host
	owner cipher.PubKey
	// runAs, when set, is the user the shell and Exec run as.
	runAs *runAs

	mu   sync.Mutex
	sess *ptySession
	rdr  *sessionReader
}

// newSessionPtyGateway returns a session gateway. owner is the authenticated remote PK (zero
// for the local CLI socket) used to authorize reattach.
func newSessionPtyGateway(h *Host, owner cipher.PubKey) *sessionPtyGateway {
	return &sessionPtyGateway{h: h, owner: owner}
}

// Start spawns and registers a session. Legacy clients never learn the id, so they cannot
// reattach, but the shell survives a drop until the GC reaps it.
func (g *sessionPtyGateway) Start(req *CommandReq, _ *struct{}) error {
	_, err := g.start(req)
	return err
}

// StartSession is Start that also returns the session id for a later Attach. Hosts without
// persistence do not expose it.
func (g *sessionPtyGateway) StartSession(req *CommandReq, sid *string) error {
	id, err := g.start(req)
	if err != nil {
		return err
	}
	*sid = id
	return nil
}

// start spawns the shell + registers the session, returning its id.
func (g *sessionPtyGateway) start(req *CommandReq) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sess != nil {
		return "", ErrPtyAlreadyRunning
	}
	p := NewPty()
	p.runAsSet(g.runAs)
	if err := p.Start(req.Name, req.Arg, req.Size, req.Env); err != nil {
		return "", err
	}
	sess := newPtySession(newSessionID(), g.owner, p)
	sess.runAs = g.runAs
	g.h.sessions.add(sess)
	g.sess = sess
	g.rdr = sess.follow()
	return sess.id, nil
}

// Attach binds a fresh gateway to a running session and replays its output. It refuses
// another owner's session so one peer cannot hijack a shell.
func (g *sessionPtyGateway) Attach(sid *string, _ *struct{}) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sess != nil {
		return ErrPtyAlreadyRunning
	}
	sess, ok := g.h.sessions.get(*sid)
	if !ok {
		return ErrSessionNotFound
	}
	if sess.ownerPK != g.owner || !g.runAs.same(sess.runAs) {
		return ErrSessionNotOwned
	}
	g.sess = sess
	g.rdr = sess.followReplay()
	return nil
}

// Read returns session output, blocking until some is available. It must not hold g.mu while
// blocking, or Write and Stop would stall.
func (g *sessionPtyGateway) Read(reqN *int, respB *[]byte) error {
	g.mu.Lock()
	rdr := g.rdr
	g.mu.Unlock()
	if rdr == nil {
		return ErrPtyNotRunning
	}
	n := *reqN
	if n <= 0 {
		return fmt.Errorf("invalid read size: %d", n)
	}
	if n > maxPtyReadSize {
		n = maxPtyReadSize
	}
	b := make([]byte, n)
	nr, err := rdr.Read(b)
	*respB = b[:nr]
	return err
}

// Write forwards client input (stdin) to the session's pty.
func (g *sessionPtyGateway) Write(reqB *[]byte, respN *int) error {
	g.mu.Lock()
	sess := g.sess
	g.mu.Unlock()
	if sess == nil {
		return ErrPtyNotRunning
	}
	var err error
	*respN, err = sess.write(*reqB)
	return err
}

// SetPtySize forwards a resize to the session's pty.
func (g *sessionPtyGateway) SetPtySize(size *WinSize, _ *struct{}) error {
	g.mu.Lock()
	sess := g.sess
	g.mu.Unlock()
	if sess == nil {
		return ErrPtyNotRunning
	}
	return sess.setSize(size)
}

// Stop kills the shell and removes the session, unlike detach.
func (g *sessionPtyGateway) Stop(_, _ *struct{}) error {
	g.mu.Lock()
	sess, rdr := g.sess, g.rdr
	g.mu.Unlock()
	if sess == nil {
		return ErrPtyNotRunning
	}
	if rdr != nil {
		_ = rdr.Close() //nolint:errcheck
	}
	g.h.sessions.remove(sess.id)
	return sess.stop()
}

// Ping is the no-op keepalive round-trip (see LocalPtyGateway.Ping).
func (g *sessionPtyGateway) Ping(_, _ *struct{}) error { return nil }

// Exec is independent of the persistent session, so it uses the stateless LocalPtyGateway.
func (g *sessionPtyGateway) Exec(req *CommandExecReq, resp *CommandExecResult) error {
	return (&LocalPtyGateway{runAs: g.runAs}).Exec(req, resp)
}

// detach releases the follower without killing the shell, leaving the session for reattach
// until the GC reaps it.
func (g *sessionPtyGateway) detach() {
	g.mu.Lock()
	rdr := g.rdr
	g.mu.Unlock()
	if rdr != nil {
		_ = rdr.Close() //nolint:errcheck
	}
}
