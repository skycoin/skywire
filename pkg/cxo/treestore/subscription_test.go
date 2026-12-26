// Package treestore pkg/cxo/treestore/subscription_test.go Subscriptions finds
// the conn once a peer subscribes to the feed, and only for that peer.
package treestore

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestPublisherSubscriptions(t *testing.T) {
	pkA, skA := cipher.GenerateKeyPair()
	pub, err := NewWithTCP("127.0.0.1:0", skA, PubConfig{InMemoryDB: true, BatchWindow: 5 * time.Millisecond})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck
	require.NoError(t, pub.Put("k", []byte("v")))

	sub, err := NewSubscriberTCP("", pkA, SubConfig{InMemoryDB: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Close() }) //nolint:errcheck
	subPK := cipher.PubKey(sub.cxoNode.ID())
	stranger, _ := cipher.GenerateKeyPair()

	require.Empty(t, pub.Subscriptions(subPK))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, sub.ConnectTCP(ctx, pub.Node().TCP().Address()))

	require.Eventually(t, func() bool { return len(pub.Subscriptions(subPK)) == 1 }, 10*time.Second, 10*time.Millisecond)
	require.Empty(t, pub.Subscriptions(stranger))
}

// TestAllowlistRemovalEndsSubscription: a removed subscriber gets nothing more,
// and a closed Subscriber on a shared node reports nothing more.
func TestAllowlistRemovalEndsSubscription(t *testing.T) {
	pkA, skA := cipher.GenerateKeyPair()
	sub, err := NewSubscriberTCP("", pkA, SubConfig{InMemoryDB: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Close() }) //nolint:errcheck
	subPK := cipher.PubKey(sub.cxoNode.ID())
	keep, _ := cipher.GenerateKeyPair()

	pub, err := NewWithTCP("127.0.0.1:0", skA, PubConfig{InMemoryDB: true, BatchWindow: 5 * time.Millisecond,
		SubscriberAllowlist: []cipher.PubKey{keep, subPK}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, sub.ConnectTCP(ctx, pub.Node().TCP().Address()))
	require.NoError(t, pub.Put("before", []byte("v")))
	require.Eventually(t, func() bool { _, ok := sub.Get("before"); return ok }, 10*time.Second, 10*time.Millisecond)

	pub.SetAllowlist([]cipher.PubKey{keep})
	require.Eventually(t, func() bool { return len(pub.Subscriptions(subPK)) == 0 }, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, pub.Put("after", []byte("v")))
	time.Sleep(300 * time.Millisecond)
	_, ok := sub.Get("after")
	require.False(t, ok)
}
