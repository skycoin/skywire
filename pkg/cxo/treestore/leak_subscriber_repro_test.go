package treestore

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestPublisherCleanupBoundedWithSubscriber checks that republishing a large value to a
// fixed path keeps the publisher's CXDS bounded while a subscriber is attached.
func TestPublisherCleanupBoundedWithSubscriber(t *testing.T) {
	// This depends on Node.Close not deadlocking in fillHead.request or leaking the Index loop.
	pkA, skA := cipher.GenerateKeyPair()

	pub, err := NewWithTCP("127.0.0.1:0", skA, PubConfig{
		InMemoryDB:  true,
		BatchWindow: 5 * time.Millisecond,
	})
	require.NoError(t, err, "NewWithTCP publisher")
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck

	addr := pub.Node().TCP().Address()
	require.NotEmpty(t, addr)

	sub, err := NewSubscriberTCP("", pkA, SubConfig{InMemoryDB: true})
	require.NoError(t, err, "NewSubscriberTCP")
	t.Cleanup(func() { _ = sub.Close() }) //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, sub.ConnectTCP(ctx, addr), "ConnectTCP")

	mkRandom := func(size int) []byte {
		b := make([]byte, size)
		_, _ = rand.Read(b)
		return b
	}

	// all-transports pattern: one fixed path, a fresh large value every tick.
	for range 40 {
		require.NoError(t, pub.Put("all-transports", mkRandom(2*1024*1024)))
		require.NoError(t, pub.Flush())
		time.Sleep(20 * time.Millisecond)
	}

	cxds := pub.cxoNode.Container().DB().CXDS()
	all, _ := cxds.Amount()
	vol, _ := cxds.Volume()
	rcHist := map[uint32]int{}
	if err := cxds.Iterate(func(_ skycipher.SHA256, rc uint32, _ []byte) error { rcHist[rc]++; return nil }); err != nil {
		t.Fatalf("Iterate: %v", err)
	}
	t.Logf("After 40 ticks with subscriber: amount=%d volume=%d rcHist=%v", all, vol, rcHist)

	// keepLast=1 means about 4 MB steady, so over 16 MB means cleanup is defeated.
	const limit = 16 * 1024 * 1024
	if vol = awaitVolumeBound(t, cxds, limit, 30*time.Second); vol > limit {
		t.Errorf("CXDS volume %d > 16 MB — leak with a subscriber connected (per-Root retention should be ~4 MB)", vol)
	}
}

// TestSubscriberCXDSBounded checks that a subscriber that owns its node also sweeps old
// Roots, or InMemoryDB grows without bound.
func TestSubscriberCXDSBounded(t *testing.T) {
	pkA, skA := cipher.GenerateKeyPair()

	pub, err := NewWithTCP("127.0.0.1:0", skA, PubConfig{
		InMemoryDB:  true,
		BatchWindow: 5 * time.Millisecond,
	})
	require.NoError(t, err, "NewWithTCP publisher")
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck

	addr := pub.Node().TCP().Address()
	require.NotEmpty(t, addr)

	sub, err := NewSubscriberTCP("", pkA, SubConfig{InMemoryDB: true})
	require.NoError(t, err, "NewSubscriberTCP")
	t.Cleanup(func() { _ = sub.Close() }) //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, sub.ConnectTCP(ctx, addr), "ConnectTCP")

	mkRandom := func(size int) []byte {
		b := make([]byte, size)
		_, _ = rand.Read(b)
		return b
	}

	const ticks = 40
	for range ticks {
		require.NoError(t, pub.Put("all-transports", mkRandom(2*1024*1024)))
		require.NoError(t, pub.Flush())
		time.Sleep(20 * time.Millisecond)
	}

	// Let the last fills land and the sweep run.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := sub.Get("all-transports"); ok {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(2 * time.Second)

	cxds := sub.cxoNode.Container().DB().CXDS()
	amount, _ := cxds.Amount()
	vol, _ := cxds.Volume()
	t.Logf("subscriber CXDS after %d republishes: amount=%d volume=%d", ticks, amount, vol)

	if vol > 16*1024*1024 {
		t.Errorf("subscriber CXDS volume %d > 16 MB after %d republishes of a single 2 MB leaf — "+
			"superseded Roots and their objects are never released", vol, ticks)
	}
}
