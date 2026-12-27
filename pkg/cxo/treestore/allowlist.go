// Package treestore pkg/cxo/treestore/allowlist.go c2-net-cxo
//
// Access control for Publisher. An empty allowlist accepts any peer, and rejection is
// generic. allowState is built before the node so the hook and SetAllowlist share it.
package treestore

import (
	"cmp"
	"errors"
	"slices"
	"sync"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
)

// maxDeniedTracked caps the distinct denied-subscriber PKs allowState
// remembers, so a flood of probing peers can't grow the map unbounded.
const maxDeniedTracked = 32

// errSubscribeRejected is deliberately vague, so a probing peer cannot tell "feed not
// found" from "not on the allowlist".
var errSubscribeRejected = errors.New("subscribe rejected")

// subscribeHook returns an OnSubscribeRemoteFunc bound to allow. NewWithDMSG wires it
// before the node is constructed.
func subscribeHook(allow *allowState) func(*node.Conn, skycipher.PubKey) error {
	return func(c *node.Conn, _ skycipher.PubKey) error {
		pk := subscriberKey(c)
		if !allow.permits(pk) {
			allow.recordDenied(pk)
			return errSubscribeRejected
		}
		return nil
	}
}

// subscriberKey is the key the allowlist is checked against. PeerID is only what
// the peer says, so it counts just for a transport that proves nothing.
func subscriberKey(c *node.Conn) cipher.PubKey {
	if pk := c.PeerKeyProven(); pk != (skycipher.PubKey{}) {
		return cipher.PubKey(pk)
	}
	return cipher.PubKey(c.PeerID())
}

// DeniedSub is a subscriber the allowlist turned away, shown by `skywire cli visor state`
// to explain why a consumer is not filling, such as a different CXO node key.
type DeniedSub struct {
	PK        cipher.PubKey
	Count     int
	LastNanos int64
}

// allowState is the shared, mutex protected allowlist. With set false every subscribe is
// allowed, otherwise only listed PKs.
type allowState struct {
	mu      sync.RWMutex
	set     bool
	members map[cipher.PubKey]struct{}
	denied  map[cipher.PubKey]*DeniedSub
}

func newAllowState(initial []cipher.PubKey) *allowState {
	a := &allowState{denied: make(map[cipher.PubKey]*DeniedSub)}
	a.replace(initial)
	return a
}

// recordDenied counts a refused pk for the `visor state` diagnostics. New PKs are dropped
// once maxDeniedTracked distinct ones are tracked.
func (a *allowState) recordDenied(pk cipher.PubKey) {
	now := time.Now().UnixNano()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.denied == nil {
		a.denied = make(map[cipher.PubKey]*DeniedSub)
	}
	if d, ok := a.denied[pk]; ok {
		d.Count++
		d.LastNanos = now
		return
	}
	if len(a.denied) >= maxDeniedTracked {
		return
	}
	a.denied[pk] = &DeniedSub{PK: pk, Count: 1, LastNanos: now}
}

// deniedList returns a snapshot of denied subscribers, most-recent first.
func (a *allowState) deniedList() []DeniedSub {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.denied) == 0 {
		return nil
	}
	out := make([]DeniedSub, 0, len(a.denied))
	for _, d := range a.denied {
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b DeniedSub) int {
		return cmp.Compare(b.LastNanos, a.LastNanos)
	})
	return out
}

// replace swaps the allowlist atomically. nil opens it to all, and an empty non-nil slice
// closes it to all.
func (a *allowState) replace(pks []cipher.PubKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if pks == nil {
		a.set = false
		a.members = nil
		return
	}
	a.set = true
	a.members = make(map[cipher.PubKey]struct{}, len(pks))
	for _, pk := range pks {
		a.members[pk] = struct{}{}
	}
}

// permits reports whether pk may subscribe. Returns true when the
// gate is disabled.
func (a *allowState) permits(pk cipher.PubKey) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !a.set {
		return true
	}
	_, ok := a.members[pk]
	return ok
}

// list returns a snapshot copy of the current allowed PKs. Returns
// nil when the gate is disabled.
func (a *allowState) list() []cipher.PubKey {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !a.set {
		return nil
	}
	out := make([]cipher.PubKey, 0, len(a.members))
	for pk := range a.members {
		out = append(out, pk)
	}
	return out
}
