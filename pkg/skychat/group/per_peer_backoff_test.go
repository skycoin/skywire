// Tests of the manager's per-(group, peer) reconnect backoff helpers in isolation.
package group

import (
	"errors"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// newPeerBackoffTestManager returns a Manager with only the maps the per-peer backoff
// helpers use, which is all they touch.
func newPeerBackoffTestManager(t *testing.T) *Manager {
	t.Helper()
	return &Manager{
		log:                logging.MustGetLogger("skychat-group-manager-test"),
		reconnectState:     make(map[string]*reconnectState),
		peerReconnectState: make(map[string]map[cipher.PubKey]*reconnectState),
	}
}

func TestPeerReconnectShouldAttemptDefaultsTrue(t *testing.T) {
	// No prior failure recorded → should attempt. Mirrors
	// reconnectShouldAttempt's contract for the session-level path.
	m := newPeerBackoffTestManager(t)
	pk, _ := cipher.GenerateKeyPair()
	if !m.peerReconnectShouldAttempt("group-1", pk, time.Now().UTC()) {
		t.Errorf("expected true when no peer state exists, got false")
	}
}

func TestPeerReconnectRecordFailureExtendsBackoff(t *testing.T) {
	// No change until reconnectBackoffFailures1, then nextAttempt moves out by
	// reconnectBackoffInterval1, on the same schedule as reconnectRecordFailure.
	m := newPeerBackoffTestManager(t)
	pk, _ := cipher.GenerateKeyPair()
	id := "group-1"
	now := time.Now().UTC()
	err := errors.New("synthetic peer reconnect failure")
	for i := uint32(1); i < reconnectBackoffFailures1; i++ {
		m.peerReconnectRecordFailure(id, pk, err)
		if !m.peerReconnectShouldAttempt(id, pk, now) {
			t.Errorf("at failure=%d (below threshold), expected shouldAttempt=true", i)
		}
	}
	// Threshold cross — extends by reconnectBackoffInterval1.
	m.peerReconnectRecordFailure(id, pk, err)
	if m.peerReconnectShouldAttempt(id, pk, now) {
		t.Errorf("at failure=%d (threshold), expected shouldAttempt=false within backoff window", reconnectBackoffFailures1)
	}
	// And shouldAttempt flips back to true once the backoff window
	// passes — the underlying nextAttempt is a wall-clock time.
	future := now.Add(reconnectBackoffInterval1 + time.Second)
	if !m.peerReconnectShouldAttempt(id, pk, future) {
		t.Errorf("after backoff window elapsed, expected shouldAttempt=true")
	}
}

func TestPeerReconnectClearDropsState(t *testing.T) {
	// Success clears the entry so the next failure starts from zero, and empties the outer map.
	m := newPeerBackoffTestManager(t)
	pk, _ := cipher.GenerateKeyPair()
	id := "group-1"
	// Force a known backoff state.
	for range uint32(reconnectBackoffFailures1) {
		m.peerReconnectRecordFailure(id, pk, errors.New("force-state"))
	}
	if m.peerReconnectShouldAttempt(id, pk, time.Now().UTC()) {
		t.Fatalf("test setup: expected backoff engaged after %d failures", reconnectBackoffFailures1)
	}
	m.peerReconnectClear(id, pk)
	if !m.peerReconnectShouldAttempt(id, pk, time.Now().UTC()) {
		t.Errorf("after clear, expected shouldAttempt=true (fresh state)")
	}
	if _, ok := m.peerReconnectState[id]; ok {
		t.Errorf("after clearing the only peer for group, expected outer map[id] to be deleted")
	}
}

func TestPeerReconnectIndependentBetweenPeers(t *testing.T) {
	// One wedged peer's backoff must not gate a healthy peer's next attempt.
	m := newPeerBackoffTestManager(t)
	wedged, _ := cipher.GenerateKeyPair()
	healthy, _ := cipher.GenerateKeyPair()
	id := "group-1"
	for range uint32(reconnectBackoffFailures1) {
		m.peerReconnectRecordFailure(id, wedged, errors.New("force-state"))
	}
	now := time.Now().UTC()
	if m.peerReconnectShouldAttempt(id, wedged, now) {
		t.Errorf("wedged peer: expected shouldAttempt=false in backoff window")
	}
	if !m.peerReconnectShouldAttempt(id, healthy, now) {
		t.Errorf("healthy peer: expected shouldAttempt=true (independent of wedged peer's backoff)")
	}
}

func TestPeerReconnectIndependentBetweenGroups(t *testing.T) {
	// Backoff is per group, so a peer wedged in group A does not lock out group B.
	m := newPeerBackoffTestManager(t)
	pk, _ := cipher.GenerateKeyPair()
	for range uint32(reconnectBackoffFailures1) {
		m.peerReconnectRecordFailure("group-a", pk, errors.New("force-state"))
	}
	now := time.Now().UTC()
	if m.peerReconnectShouldAttempt("group-a", pk, now) {
		t.Errorf("group-a state should be in backoff after %d failures", reconnectBackoffFailures1)
	}
	if !m.peerReconnectShouldAttempt("group-b", pk, now) {
		t.Errorf("group-b state should be fresh: per-(group, peer) keying")
	}
}

func TestPeerReconnectSecondThresholdExtendsLonger(t *testing.T) {
	// At reconnectBackoffFailures2 the wait grows to reconnectBackoffInterval2, as for sessions.
	m := newPeerBackoffTestManager(t)
	pk, _ := cipher.GenerateKeyPair()
	for range uint32(reconnectBackoffFailures2) {
		m.peerReconnectRecordFailure("group-1", pk, errors.New("force-state"))
	}
	now := time.Now().UTC()
	if m.peerReconnectShouldAttempt("group-1", pk, now) {
		t.Errorf("at failures=%d, expected shouldAttempt=false in long-backoff window", reconnectBackoffFailures2)
	}
	// Just past the first threshold's window — should still be in
	// backoff because the second threshold extended further.
	pastShort := now.Add(reconnectBackoffInterval1 + time.Second)
	if m.peerReconnectShouldAttempt("group-1", pk, pastShort) {
		t.Errorf("after short-interval elapsed, second-threshold backoff should still be engaged")
	}
	// Past the long window — should be true again.
	pastLong := now.Add(reconnectBackoffInterval2 + time.Second)
	if !m.peerReconnectShouldAttempt("group-1", pk, pastLong) {
		t.Errorf("after long-interval elapsed, expected shouldAttempt=true")
	}
}
