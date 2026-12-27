// Tests that evicted PKs have their per-peer reconnect state cleared, or a re-added member
// would inherit a stale backoff window.
package group

import (
	"errors"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestPeerReconnectClearOnRosterEvictionLetsReAddReconnect(t *testing.T) {
	// After the eviction clear, a re-added peer must not inherit the old backoff window.
	m := newPeerBackoffTestManager(t)
	pk, _ := cipher.GenerateKeyPair()
	id := "group-evict-test"
	for range uint32(reconnectBackoffFailures1) {
		m.peerReconnectRecordFailure(id, pk, errors.New("force-state"))
	}
	now := time.Now().UTC()
	if m.peerReconnectShouldAttempt(id, pk, now) {
		t.Fatalf("test setup: expected backoff engaged for evict-test peer")
	}
	// What Manager does after SetAllowlist returns evicted PKs.
	m.peerReconnectClear(id, pk)
	if !m.peerReconnectShouldAttempt(id, pk, now) {
		t.Errorf("after eviction clear, expected shouldAttempt=true (fresh backoff state)")
	}
}

func TestPeerReconnectClearOneOfManyKeepsOthers(t *testing.T) {
	// Evicting one peer must not clear another peer's backoff in the same group.
	m := newPeerBackoffTestManager(t)
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	id := "group-evict-test"
	for range uint32(reconnectBackoffFailures1) {
		m.peerReconnectRecordFailure(id, a, errors.New("force-state"))
		m.peerReconnectRecordFailure(id, b, errors.New("force-state"))
	}
	m.peerReconnectClear(id, a)
	now := time.Now().UTC()
	if !m.peerReconnectShouldAttempt(id, a, now) {
		t.Errorf("after evicting a, expected a-state cleared (shouldAttempt=true)")
	}
	if m.peerReconnectShouldAttempt(id, b, now) {
		t.Errorf("after evicting a, expected b-state preserved (shouldAttempt=false in backoff)")
	}
	if _, ok := m.peerReconnectState[id]; !ok {
		t.Errorf("outer-map should still contain id while other peers remain")
	}
}
