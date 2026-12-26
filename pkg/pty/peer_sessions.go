// Package pty pkg/pty/peer_sessions.go c3-vis-pty
package pty

import (
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
)

// PeerSessions knows how to end what each peer has open. The zero value works,
// and a nil one keeps nothing.
type PeerSessions struct {
	mu   sync.Mutex
	open map[cipher.PubKey]map[*peerSession]struct{}
}

type peerSession struct{ end func() }

// Add records a session of pk and returns the function that forgets it. Call it
// before the whitelist check, so that a key removed meanwhile is caught.
func (p *PeerSessions) Add(pk cipher.PubKey, end func()) (forget func()) {
	if p == nil || pk.Null() {
		return func() {}
	}
	session := &peerSession{end: end}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.open == nil {
		p.open = make(map[cipher.PubKey]map[*peerSession]struct{})
	}
	if p.open[pk] == nil {
		p.open[pk] = make(map[*peerSession]struct{})
	}
	p.open[pk][session] = struct{}{}
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.open[pk], session)
		if len(p.open[pk]) == 0 {
			delete(p.open, pk)
		}
	}
}

// End ends every session of pk without waiting for them, and returns how many.
func (p *PeerSessions) End(pk cipher.PubKey) int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for session := range p.open[pk] {
		go session.end()
	}
	return len(p.open[pk])
}

// PeerSessionsSet gives the host the visor's record of open sessions. Call it
// before the host serves.
func (h *Host) PeerSessionsSet(sessions *PeerSessions) { h.peerSessions = sessions }

// ShellsEnd stops the shells pk left running to come back to.
func (h *Host) ShellsEnd(pk cipher.PubKey) {
	for _, session := range h.sessions.removeOwned(pk) {
		go session.stop() //nolint:errcheck
	}
}

func (r *sessionRegistry) removeOwned(pk cipher.PubKey) []*ptySession {
	r.mu.Lock()
	defer r.mu.Unlock()
	var owned []*ptySession
	for id, session := range r.m {
		if session.ownerPK == pk {
			owned = append(owned, session)
			delete(r.m, id)
		}
	}
	return owned
}
