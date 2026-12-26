// Package visor pkg/visor/pairing.go c3-vis-core
// Visor wrapper around the skychat pairing package, with an in-memory ring of received
// messages that RPC clients poll.
package visor

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/pairing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// pairConnectTimeout bounds the PairAdd dmsg dial, so an unreachable peer does not stall the
// HTTP request. The subscriber reconnects on next Resume.
const pairConnectTimeout = 15 * time.Second

// ErrPairingDisabled is returned when the pairing manager did not start (no dmsg or store).
var ErrPairingDisabled = errors.New("pairing: manager not initialized")

// defaultInboxCap bounds the pair message ring so a slow consumer cannot grow it.
const defaultInboxCap = 1024

// PairAdd creates the pair, publisher and subscriber for peerPK. The peer must also call it,
// and repeating it returns nil.
func (v *Visor) PairAdd(peerPK cipher.PubKey) error {
	mgr := v.pairManager()
	if mgr == nil {
		return ErrPairingDisabled
	}
	p, err := mgr.Add(peerPK)
	if err != nil {
		return err
	}
	// The dial is bounded since PairAdd is an HTTP request from the chat app.
	dctx, dcancel := context.WithTimeout(context.Background(), pairConnectTimeout)
	defer dcancel()
	if err := p.Connect(dctx); err != nil {
		// A failed connect is not fatal, since Resume or a retry picks up the subscriber later.
		v.log.WithError(err).
			WithField("peer", peerPK.Hex()).
			Debug("Pairing: subscriber Connect failed; pair record kept")
	}
	return nil
}

// PairList returns a snapshot of every persisted pair (pending /
// active / revoked).
func (v *Visor) PairList() ([]visorapi.PairInfo, error) {
	v.initLock.RLock()
	store := v.pairing.store
	v.initLock.RUnlock()
	if store == nil {
		return nil, ErrPairingDisabled
	}
	records, err := store.List()
	if err != nil {
		return nil, err
	}
	mgr := v.pairManager()
	out := make([]visorapi.PairInfo, 0, len(records))
	for _, r := range records {
		info := visorapi.PairInfo{
			PeerPK:        r.PeerPK,
			Status:        r.Status,
			Port:          r.Port,
			EstablishedAt: r.EstablishedAt,
			LastMessageAt: r.LastMessageAt,
		}
		// Read epochs from the live pair, since the record's ratchet may be stale.
		if r.Ratchet != nil {
			info.KeyGeneration = r.Ratchet.Generation
		}
		if mgr != nil {
			if p, live := mgr.Get(r.PeerPK); live {
				if id, ok := p.EpochID(); ok {
					info.Epoch = id.String()
					info.ForwardSecret = true
				}
			}
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b visorapi.PairInfo) int {
		return a.EstablishedAt.Compare(b.EstablishedAt)
	})
	return out, nil
}

// PairRemove closes the pair and marks its record revoked. The record is kept for audit.
func (v *Visor) PairRemove(peerPK cipher.PubKey) error {
	mgr := v.pairManager()
	if mgr == nil {
		return ErrPairingDisabled
	}
	return mgr.Remove(peerPK)
}

// PairMarkActive moves a pending pair to active when the peer's pair-ack arrives. It errors
// if pairing is disabled or there is no record.
func (v *Visor) PairMarkActive(peerPK cipher.PubKey) error {
	mgr := v.pairManager()
	if mgr == nil {
		return ErrPairingDisabled
	}
	return mgr.MarkActive(peerPK)
}

// PairSend publishes to peerPK's pair feed and returns the id the peer sees, for PairDelete.
// It returns ErrNotFound for an unpaired PK.
func (v *Visor) PairSend(peerPK cipher.PubKey, text string) (string, error) {
	mgr := v.pairManager()
	if mgr == nil {
		return "", ErrPairingDisabled
	}
	p, ok := mgr.Get(peerPK)
	if !ok {
		return "", errors.New("pairing: no live pair for peer")
	}
	id, err := p.SendID(text)
	if err != nil {
		return "", err
	}
	v.initLock.RLock()
	store := v.pairing.store
	v.initLock.RUnlock()
	if store != nil {
		_ = store.MarkMessage(peerPK, time.Now().UTC()) //nolint:errcheck
	}
	return id, nil
}

// PairDelete retracts a sent message by id through the pair feed, so it reaches the peer
// even if it is offline now.
func (v *Visor) PairDelete(peerPK cipher.PubKey, id string) error {
	mgr := v.pairManager()
	if mgr == nil {
		return ErrPairingDisabled
	}
	p, ok := mgr.Get(peerPK)
	if !ok {
		return errors.New("pairing: no live pair for peer")
	}
	return p.SendDelete(id)
}

// PairPoll returns messages with TS after since (zero means all). Messages beyond the inbox
// capacity are dropped silently, so poll often enough.
func (v *Visor) PairPoll(since time.Time) ([]visorapi.PairMessage, error) {
	v.initLock.RLock()
	inbox := v.pairing.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return nil, ErrPairingDisabled
	}
	return inbox.snapshotAfter(since), nil
}

func (v *Visor) pairManager() *pairing.Manager {
	v.initLock.RLock()
	defer v.initLock.RUnlock()
	return v.pairing.manager
}

// pairInbox is a bounded ring of inbound pair messages, drained by PairPoll.
type pairInbox struct {
	mu  sync.Mutex
	cap int
	buf []visorapi.PairMessage
}

func newPairInbox(capacity int) *pairInbox {
	if capacity <= 0 {
		capacity = defaultInboxCap
	}
	return &pairInbox{cap: capacity, buf: make([]visorapi.PairMessage, 0, capacity)}
}

func (p *pairInbox) deliver(peerPK cipher.PubKey, msg pairing.Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A chat message is named by its own id; a delete record carries the
	// id of its target instead, which is the whole point of the record.
	id := msg.ID
	if msg.Type == "" {
		id = msg.MsgID()
	}
	p.buf = append(p.buf, visorapi.PairMessage{
		PeerPK: peerPK,
		Text:   msg.Text,
		TS:     msg.TS,
		ID:     id,
		Type:   msg.Type,
	})
	if len(p.buf) > p.cap {
		// Drop the oldest entries to fit the cap. Slice copy keeps
		// the backing array bounded.
		drop := len(p.buf) - p.cap
		p.buf = append(p.buf[:0], p.buf[drop:]...)
	}
}

func (p *pairInbox) snapshotAfter(since time.Time) []visorapi.PairMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]visorapi.PairMessage, 0, len(p.buf))
	for _, m := range p.buf {
		if m.TS.After(since) {
			out = append(out, m)
		}
	}
	return out
}
