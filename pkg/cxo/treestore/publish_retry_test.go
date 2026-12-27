// Package treestore pkg/cxo/treestore/publish_retry_test.go c2-net-cxo
package treestore

import (
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// The last change before a quiet period is published once the store works again.
func TestFailedPublishIsTriedAgain(t *testing.T) {
	p, _ := newTestPublisher(t)
	feed, store := skycipher.PubKey(p.pk), p.Node().Container()
	require.NoError(t, store.DelFeed(feed))
	require.NoError(t, p.Put("a", []byte("b")))
	time.Sleep(200 * time.Millisecond)
	require.Zero(t, p.lastPublishNs.Load())
	require.NoError(t, store.AddFeed(feed))
	require.Eventually(t, func() bool { return p.lastPublishNs.Load() != 0 }, 10*time.Second, 20*time.Millisecond)
}

func TestWatchdogDoesNotStartAfterClose(t *testing.T) {
	s := new(Subscriber)
	s.closing.Store(true)
	s.reconnectWatchdogStart()
	require.Nil(t, s.reconnectStop)
}

// An empty Root of another feed on the node leaves this subscriber's content alone.
func TestEmptyRootOfAnotherFeed(t *testing.T) {
	p, _ := newTestPublisher(t)
	s, err := NewSubscriberOnNode(p.Node(), p.pk, SubConfig{InMemoryDB: true})
	require.NoError(t, err)
	defer s.Close() //nolint:errcheck
	s.applySnapshot(map[string][]byte{"a": []byte("b")})
	other, _ := skycipher.GenerateKeyPair()
	s.handleRootFilled(&registry.Root{Pub: other})
	_, ok := s.Get("a")
	require.True(t, ok)
}
