// Package cliskychat cmd/skywire-cli/commands/skychat/ssemessage.go c4-vis-cli
package cliskychat

import (
	"errors"
	"net"
	"sync"
	"time"
)

// sseMessage is one message of skychat's /sse stream.
type sseMessage struct {
	Sender  string `json:"sender"`
	Message string `json:"message"`
	Network string `json:"network,omitempty"`
	Dir     string `json:"dir,omitempty"` // "in" | "out" | future: "relay" | "group-in" | "group-out"
	ID      string `json:"id,omitempty"`
	To      string `json:"to,omitempty"`
	Len     int    `json:"len,omitempty"`

	// History is "true" on the stored messages sent at each connect. They have
	// no direction, only the sender "self" on the visor's own.
	History string    `json:"history,omitempty"`
	Peer    string    `json:"peer,omitempty"`
	TS      time.Time `json:"ts,omitzero"`
}

// normalize fills the direction and the recipient that a stored message, or an
// older skychat, leaves out.
func (m *sseMessage) normalize() {
	if m.History == "true" && m.Sender == "self" {
		m.Dir = "out"
		if m.To == "" {
			m.To = m.Peer
		}
	}
	if m.Dir == "" {
		m.Dir = "in"
	}
}

// repeated reports whether this stored message was sent before the last
// connection ended at until, and so was shown already.
func (m *sseMessage) repeated(until time.Time) bool {
	return m.History == "true" && !until.IsZero() && !m.TS.After(until)
}

// conversation is the key of the peer the message belongs to.
func (m *sseMessage) conversation() string {
	if m.Dir == "out" && m.To != "" {
		return m.To
	}
	return m.Sender
}

// sentEchoes holds what this screen sent and shows already, as the stream
// mirrors every sent message.
type sentEchoes struct {
	mu      sync.Mutex
	waiting map[[2]string]int
}

func (s *sentEchoes) add(to, text string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiting == nil {
		s.waiting = map[[2]string]int{}
	}
	key := [2]string{to, text}
	if s.waiting[key] += n; s.waiting[key] <= 0 {
		delete(s.waiting, key)
	}
}

// take reports whether the message is one of them, and forgets it.
func (s *sentEchoes) take(to, text string) bool {
	s.mu.Lock()
	waiting := s.waiting[[2]string{to, text}] > 0
	s.mu.Unlock()
	if waiting {
		s.add(to, text, -1)
	}
	return waiting
}

// sendRefusedError is an answer of the chat app that it did not send.
type sendRefusedError struct{ text string }

func (e *sendRefusedError) Error() string { return e.text }

// sendRepeatable reports whether a failed send cannot have reached the peer.
// After a timeout the chat app may have sent the message.
func sendRepeatable(err error) bool {
	var refused *sendRefusedError
	var dial *net.OpError
	return errors.As(err, &refused) || errors.As(err, &dial) && dial.Op == "dial"
}
