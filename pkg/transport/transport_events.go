// Package transport pkg/transport/transport_events.go c2-net-transport
package transport

import (
	"maps"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TransportEvent is one open or close in the manager's bounded history, with the close
// reason. `visor state --select diag` shows them.
type TransportEvent struct {
	At        time.Time     `json:"at"`
	Event     string        `json:"event"` // "open" or "close"
	ID        uuid.UUID     `json:"id"`
	Type      string        `json:"type"`
	Remote    cipher.PubKey `json:"remote"`
	Label     Label         `json:"label"`
	Initiator bool          `json:"initiator"`
	// Reason says what decided a close, such as "read: EOF". Empty on an open.
	Reason string `json:"reason,omitempty"`
	// AgeS is how long the transport had been open when it closed.
	AgeS float64 `json:"age_s,omitempty"`
}

// TransportEventRingSize is the events kept. It is large because public visors churn through
// hundreds in minutes.
const TransportEventRingSize = 2048

// TransportLastCloseMax is how many transports' last close is remembered. Open churn never
// evicts these.
const TransportLastCloseMax = 1024

type tpEventRing struct {
	mu   sync.Mutex
	buf  []TransportEvent
	next int
	full bool
}

func (r *tpEventRing) add(e TransportEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.buf == nil {
		r.buf = make([]TransportEvent, TransportEventRingSize)
	}
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
}

// snapshot returns the events oldest first.
func (r *tpEventRing) snapshot() []TransportEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.buf == nil {
		return nil
	}
	if !r.full {
		return append([]TransportEvent(nil), r.buf[:r.next]...)
	}
	out := make([]TransportEvent, 0, len(r.buf))
	out = append(out, r.buf[r.next:]...)
	out = append(out, r.buf[:r.next]...)
	return out
}

// tpLastCloseMap holds each transport's last close, evicting the oldest. A repeat close keeps
// its position, so flapping cannot push others out.
type tpLastCloseMap struct {
	mu sync.Mutex
	m  map[uuid.UUID]TransportEvent
	// ids is the insertion order, oldest first, with exactly one entry per
	// key in m.
	ids []uuid.UUID
}

func (c *tpLastCloseMap) add(e TransportEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = make(map[uuid.UUID]TransportEvent)
	}
	if _, ok := c.m[e.ID]; !ok {
		for len(c.ids) >= TransportLastCloseMax {
			delete(c.m, c.ids[0])
			c.ids = c.ids[1:]
		}
		c.ids = append(c.ids, e.ID)
	}
	c.m[e.ID] = e
}

// snapshot returns a copy of the map.
func (c *tpLastCloseMap) snapshot() map[uuid.UUID]TransportEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) == 0 {
		return nil
	}
	out := make(map[uuid.UUID]TransportEvent, len(c.m))
	maps.Copy(out, c.m)
	return out
}

// Events returns the manager's transport open/close history, oldest first.
func (tm *Manager) Events() []TransportEvent {
	return tm.events.snapshot()
}

// LastCloses returns the last close per transport id, up to TransportLastCloseMax, unaffected
// by open churn.
func (tm *Manager) LastCloses() map[uuid.UUID]TransportEvent {
	return tm.lastCloses.snapshot()
}

// track records mt's open and arranges for its close, with reason, to be
// recorded too. Called wherever a transport enters tm.tps.
func (tm *Manager) track(mt *ManagedTransport) {
	if mt == nil {
		return
	}
	if mt.openedAt.IsZero() {
		mt.openedAt = time.Now()
	}
	tm.events.add(TransportEvent{
		At: mt.openedAt, Event: "open", ID: mt.Entry.ID, Type: string(mt.Entry.Type),
		Remote: mt.rPK, Label: mt.Entry.Label, Initiator: mt.initiator,
	})
	mt.onClose = func(reason string) {
		ev := TransportEvent{
			At: time.Now(), Event: "close", ID: mt.Entry.ID, Type: string(mt.Entry.Type),
			Remote: mt.rPK, Label: mt.Entry.Label, Initiator: mt.initiator,
			Reason: reason, AgeS: time.Since(mt.openedAt).Seconds(),
		}
		tm.events.add(ev)
		tm.lastCloses.add(ev)
		// Both close paths pass here once, guarded by mt.done, so tell everything on the transport it
		// is gone.
		tm.fireTransportClosed(mt.Entry.ID)
	}
}
