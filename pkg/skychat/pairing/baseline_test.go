// Package pairing baseline tests for 1:1 pair DMs cover reconnect after close and CXO
// replay of messages published while the subscriber was gone.
package pairing

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
	"github.com/skycoin/skywire/pkg/logging"
)

// pairTestRig holds the per-side state of a two-pair test, so test bodies stay focused on
// the scenario.
type pairTestRig struct {
	env *dmsgtest.Env

	mgrA, mgrB     *Manager
	pairA, pairB   *Pair
	inboxA, inboxB *testInbox
	pkA, pkB       cipher.PubKey
}

// newPairTestRig starts a 1-server, 2-client dmsg env with a pairing.Manager per side.
// It registers handlers before Add so the first Root is surfaced.
func newPairTestRig(t *testing.T) *pairTestRig {
	t.Helper()

	pkA, skA := cipher.GenerateKeyPair()
	pkB, skB := cipher.GenerateKeyPair()

	env := dmsgtest.NewEnv(t, dmsgtest.DefaultTimeout)
	env.Discovery()
	require.NoError(t, env.Startup(dmsgtest.DefaultTimeout, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)

	dmsgA, err := env.NewClientWithKeys(pkA, skA, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)
	dmsgB, err := env.NewClientWithKeys(pkB, skB, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)
	waitDmsgReady(t, dmsgA, 10*time.Second)
	waitDmsgReady(t, dmsgB, 10*time.Second)

	dirA := t.TempDir()
	dirB := t.TempDir()
	storeA, err := OpenStore(filepath.Join(dirA, "pairs.db"), skA)
	require.NoError(t, err)
	t.Cleanup(func() { _ = storeA.Close() }) //nolint:errcheck
	storeB, err := OpenStore(filepath.Join(dirB, "pairs.db"), skB)
	require.NoError(t, err)
	t.Cleanup(func() { _ = storeB.Close() }) //nolint:errcheck

	mgrA, err := NewManager(ManagerConfig{
		Store:   storeA,
		DmsgC:   dmsgA,
		MyPK:    pkA,
		MySK:    skA,
		DataDir: filepath.Join(dirA, "cxo"),
		Logger:  logging.MustGetLogger("pair-A"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgrA.Close() }) //nolint:errcheck
	mgrB, err := NewManager(ManagerConfig{
		Store:   storeB,
		DmsgC:   dmsgB,
		MyPK:    pkB,
		MySK:    skB,
		DataDir: filepath.Join(dirB, "cxo"),
		Logger:  logging.MustGetLogger("pair-B"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgrB.Close() }) //nolint:errcheck

	inboxA := newTestInbox()
	inboxB := newTestInbox()
	mgrA.SetMessageHandler(inboxA.deliver)
	mgrB.SetMessageHandler(inboxB.deliver)

	pairA, err := mgrA.Add(pkB)
	require.NoError(t, err)
	pairB, err := mgrB.Add(pkA)
	require.NoError(t, err)

	connectWithRetry(t, pairA)
	connectWithRetry(t, pairB)

	return &pairTestRig{
		env:    env,
		mgrA:   mgrA,
		mgrB:   mgrB,
		pairA:  pairA,
		pairB:  pairB,
		inboxA: inboxA,
		inboxB: inboxB,
		pkA:    pkA,
		pkB:    pkB,
	}
}

// connectWithRetry retries Connect because dials on a fresh dmsg server can fail for a
// short time under CI load.
func connectWithRetry(t *testing.T, p *Pair) {
	t.Helper()
	var lastErr error
	for attempt := range 10 {
		if err := p.Connect(context.Background()); err == nil {
			return
		} else {
			lastErr = err
		}
		time.Sleep(time.Duration(200+attempt*100) * time.Millisecond)
	}
	t.Fatalf("pairing connect retries exhausted: %v", lastErr)
}

// TestPairReceivesMessagesPublishedDuringSubscriberGap checks that messages sent while the
// subscriber was gone arrive after it re-subscribes.
func TestPairReceivesMessagesPublishedDuringSubscriberGap(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newPairTestRig(t)

	// Phase 1: prove the connected baseline. A sends, B receives.
	const helloAB = "phase-1-baseline"
	require.NoError(t, rig.pairA.Send(helloAB))
	require.NoError(t, rig.inboxB.waitFor(20*time.Second, func(msgs []testReceived) bool {
		for _, m := range msgs {
			if m.peer == rig.pkA && m.text == helloAB {
				return true
			}
		}
		return false
	}), "baseline send before gap must arrive")

	// B removes its pair, like a visor restart, then re-adds it. Messages A publishes in
	// between reach A's CXDS with no subscriber to receive them.
	require.NoError(t, rig.mgrB.Remove(rig.pkA))

	const duringGapAB = "phase-2-during-gap"
	require.NoError(t, rig.pairA.Send(duringGapAB))

	// Let A commit the leaf before B reconnects, or this would test a concurrent publish and
	// subscribe instead.
	time.Sleep(500 * time.Millisecond)

	// B re-creates the pair, and CXO's initial sync should deliver A's existing leaves,
	// including the one sent during the gap.
	pairB2, err := rig.mgrB.Add(rig.pkA)
	require.NoError(t, err)
	connectWithRetry(t, pairB2)

	// The message sent during the gap must arrive, or CXO replay on reconnect is broken.
	require.NoError(t, rig.inboxB.waitFor(20*time.Second, func(msgs []testReceived) bool {
		for _, m := range msgs {
			if m.peer == rig.pkA && m.text == duringGapAB {
				return true
			}
		}
		return false
	}), "after re-Add, B must receive the during-gap message via CXO replay")

	// A fresh send must also work, to rule out replay working while the new subscriber is dead
	// afterwards.
	const postReconnectAB = "phase-4-post-reconnect"
	require.NoError(t, rig.pairA.Send(postReconnectAB))
	require.NoError(t, rig.inboxB.waitFor(20*time.Second, func(msgs []testReceived) bool {
		for _, m := range msgs {
			if m.peer == rig.pkA && m.text == postReconnectAB {
				return true
			}
		}
		return false
	}), "post-reconnect live send must arrive on the re-Added pair")
}

// TestPairSendAfterCloseReturnsClosedError checks that Send after Close returns
// ErrPairClosed instead of dereferencing a nil publisher.
func TestPairSendAfterCloseReturnsClosedError(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newPairTestRig(t)

	// Sanity: a healthy Send works before Close.
	require.NoError(t, rig.pairA.Send("pre-close"))

	// Close the pair. mgrA.Remove tears down both publisher and
	// subscriber and nils them out internally.
	require.NoError(t, rig.mgrA.Remove(rig.pkB))

	// The Pair pointer the test still holds is now closed. Send
	// MUST return ErrPairClosed, not panic.
	err := rig.pairA.Send("post-close")
	require.Error(t, err)
	require.ErrorIs(t, err, ErrPairClosed,
		"Send after Close must return ErrPairClosed, got: %v", err)
}

// TestPairConnectAfterCloseReturnsClosedError checks that Connect after Close returns
// ErrPairClosed instead of dereferencing a nil subscriber.
func TestPairConnectAfterCloseReturnsClosedError(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newPairTestRig(t)

	// Close pairA's underlying pair via the manager. The cached
	// rig.pairA pointer now references a closed Pair.
	require.NoError(t, rig.mgrA.Remove(rig.pkB))

	err := rig.pairA.Connect(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, ErrPairClosed,
		"Connect after Close must return ErrPairClosed, got: %v", err)
}

// TestPairCloseIsIdempotent checks that Close may safely be called more than once.
func TestPairCloseIsIdempotent(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newPairTestRig(t)

	require.NoError(t, rig.pairA.Close())
	// Second Close must not panic and must return nil — there's
	// nothing left to tear down.
	require.NoError(t, rig.pairA.Close())
}

// Fails the build if ErrPairClosed is renamed or leaves the public surface.
var _ = errors.Is(ErrPairClosed, ErrPairClosed)
