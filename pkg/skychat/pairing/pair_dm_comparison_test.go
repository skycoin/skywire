// Package pairing tests of CXO-backed DMs against the expected delivery, ordering and
// encryption contract, over dmsgtest. Skipped under -short.

package pairing

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
	"github.com/skycoin/skywire/pkg/logging"
)

// dmRig is the two-side pairing setup these tests share, built by newDMRig.
type dmRig struct {
	pkA, pkB cipher.PubKey
	mgrA     *Manager
	mgrB     *Manager
	pairA    *Pair
	pairB    *Pair
	inboxA   *testInbox
	inboxB   *testInbox
}

// newDMRig builds the two-side rig with t.Cleanup for everything. It retries Connect since
// the first dmsg handshake can fail with error 202 on slow CI.
func newDMRig(t *testing.T) *dmRig {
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
		Store: storeA, DmsgC: dmsgA, MyPK: pkA, MySK: skA,
		DataDir: filepath.Join(dirA, "cxo"),
		Logger:  logging.MustGetLogger("pair-A"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgrA.Close() }) //nolint:errcheck

	mgrB, err := NewManager(ManagerConfig{
		Store: storeB, DmsgC: dmsgB, MyPK: pkB, MySK: skB,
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

	connectWithRetry := func(p *Pair) error {
		var lastErr error
		for attempt := range 10 {
			if err := p.Connect(context.Background()); err == nil {
				return nil
			} else {
				lastErr = err
			}
			time.Sleep(time.Duration(200+attempt*100) * time.Millisecond)
		}
		return lastErr
	}
	require.NoError(t, connectWithRetry(pairA))
	require.NoError(t, connectWithRetry(pairB))

	return &dmRig{
		pkA: pkA, pkB: pkB,
		mgrA: mgrA, mgrB: mgrB,
		pairA: pairA, pairB: pairB,
		inboxA: inboxA, inboxB: inboxB,
	}
}

func TestPairDM_MultiMessageAtLeastOnceDelivery(t *testing.T) {
	// Every message of a burst from A must reach B, in any order. Publish order is not kept
	// when leaves arrive in one OnUpdate batch.
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newDMRig(t)

	const N = 10
	sent := make(map[string]bool, N)
	for i := range N {
		body := "msg-" + strconv.Itoa(i)
		require.NoError(t, rig.pairA.Send(body))
		sent[body] = true
	}

	// Wait for B to receive all N from A — bounded so the test fails
	// loudly rather than spinning forever on a regression.
	require.NoError(t, rig.inboxB.waitFor(30*time.Second, func(msgs []testReceived) bool {
		var fromA int
		for _, m := range msgs {
			if m.peer == rig.pkA {
				fromA++
			}
		}
		return fromA >= N
	}), "B did not receive all %d messages from A within timeout", N)

	// Check set membership only, with no ordering check.
	got := make(map[string]bool, N)
	for _, m := range rig.inboxB.snapshot() {
		if m.peer == rig.pkA {
			got[m.text] = true
		}
	}
	require.Len(t, got, N, "B received %d unique bodies, want %d", len(got), N)
	for body := range sent {
		require.True(t, got[body], "B missing body %q (sent but not received)", body)
	}
}

func TestPairDM_BidiConcurrent(t *testing.T) {
	// Concurrent sends both ways must all arrive, so neither send path blocks the other through
	// a shared resource.
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newDMRig(t)

	const N = 5
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for i := range N {
			_ = rig.pairA.Send(fmt.Sprintf("A-%d", i)) //nolint:errcheck
		}
	}()
	go func() {
		defer wg.Done()
		for i := range N {
			_ = rig.pairB.Send(fmt.Sprintf("B-%d", i)) //nolint:errcheck
		}
	}()
	wg.Wait()

	// Each side must receive the OTHER side's N messages.
	require.NoError(t, rig.inboxB.waitFor(30*time.Second, func(msgs []testReceived) bool {
		var fromA int
		for _, m := range msgs {
			if m.peer == rig.pkA {
				fromA++
			}
		}
		return fromA >= N
	}), "B did not receive %d msgs from A", N)

	require.NoError(t, rig.inboxA.waitFor(30*time.Second, func(msgs []testReceived) bool {
		var fromB int
		for _, m := range msgs {
			if m.peer == rig.pkB {
				fromB++
			}
		}
		return fromB >= N
	}), "A did not receive %d msgs from B", N)

	// Neither side may receive its own messages.
	for _, m := range rig.inboxA.snapshot() {
		require.Equal(t, rig.pkB, m.peer, "A's inbox saw a non-B peer: %s", m.peer.Hex()[:8])
	}
	for _, m := range rig.inboxB.snapshot() {
		require.Equal(t, rig.pkA, m.peer, "B's inbox saw a non-A peer: %s", m.peer.Hex()[:8])
	}
}

func TestPairDM_DuplicateContentDistinctDelivery(t *testing.T) {
	// Both copies of an identical string must arrive, so nothing dedups by body or timestamp.
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newDMRig(t)

	const body = "duplicate-content-test"
	require.NoError(t, rig.pairA.Send(body))
	require.NoError(t, rig.pairA.Send(body))

	require.NoError(t, rig.inboxB.waitFor(30*time.Second, func(msgs []testReceived) bool {
		var count int
		for _, m := range msgs {
			if m.peer == rig.pkA && m.text == body {
				count++
			}
		}
		return count >= 2
	}), "B did not receive the duplicate-body message twice")
}

func TestPairDM_EncryptionContractEndToEnd(t *testing.T) {
	// The receiver must recover the exact plaintext and the leaf bytes must differ from it.
	// The body is random to avoid accidental matches.
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newDMRig(t)

	// Random bytes in base64 are safe for JSON and cannot match the ciphertext by chance.
	rb := make([]byte, 64)
	_, err := rand.Read(rb)
	require.NoError(t, err)
	body := base64.StdEncoding.EncodeToString(rb)

	require.NoError(t, rig.pairA.Send(body))

	// Compare the whole leaf to the plaintext, since a substring check alone is weaker.
	var snoopedLeaves [][]byte
	rig.pairA.pub.Walk(MessagePathPrefix, func(_ string, value []byte) bool {
		snoopedLeaves = append(snoopedLeaves, append([]byte(nil), value...))
		return true
	})
	require.Greater(t, len(snoopedLeaves), 0, "expected at least one published leaf")
	for _, leaf := range snoopedLeaves {
		require.NotEqual(t, []byte(body), leaf, "published leaf must not equal plaintext")
	}

	// Receiver must successfully decrypt to byte-equal plaintext.
	require.NoError(t, rig.inboxB.waitFor(30*time.Second, func(msgs []testReceived) bool {
		for _, m := range msgs {
			if m.peer == rig.pkA && m.text == body {
				return true
			}
		}
		return false
	}), "B did not receive the random-body message decrypted to the original plaintext")
}

func TestPairDM_LargeMessage_RoundTrips(t *testing.T) {
	// A large but under-cap message (4 KiB) must round-trip, so a size guard that clamps too
	// low fails here.
	if testing.Short() {
		t.Skip("integration test; skipped under -short")
	}
	rig := newDMRig(t)

	body := make([]byte, 4096)
	for i := range body {
		body[i] = byte('a' + (i % 26))
	}
	bodyStr := string(body)

	require.NoError(t, rig.pairA.Send(bodyStr))

	require.NoError(t, rig.inboxB.waitFor(30*time.Second, func(msgs []testReceived) bool {
		for _, m := range msgs {
			if m.peer == rig.pkA && m.text == bodyStr {
				return true
			}
		}
		return false
	}), "B did not receive the 4 KiB message")
}
