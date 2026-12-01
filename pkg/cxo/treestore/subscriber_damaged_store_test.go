package treestore

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// A member store lost nodes, one in a subtree CXO skips as held. The walk used
// to fail on every later Root. Now the feed is dropped and filled again in full.
func TestSubscriber_RecoversAFeedWhoseStoreLostANode(t *testing.T) {
	for _, storeBacked := range []bool{true, false} {
		t.Run(fmt.Sprintf("StoreBacked=%v", storeBacked), func(t *testing.T) {
			subscriberDamagedStoreRecover(t, storeBacked, false)
		})
	}
	// A count left too high keeps a held parent of the lost node through the
	// drop, so only a fill that walks held subtrees finds the loss.
	t.Run("LeakedCount", func(t *testing.T) {
		subscriberDamagedStoreRecover(t, true, true)
	})
}

func subscriberDamagedStoreRecover(t *testing.T, storeBacked, leaked bool) {
	pkA, skA := cipher.GenerateKeyPair()
	_, skB := cipher.GenerateKeyPair()
	dir := t.TempDir()
	hostDir := filepath.Join(dir, "b")
	pubConf := func(d string) PubConfig {
		return PubConfig{DataDir: d, BatchWindow: 5 * time.Millisecond, NoSyncCXDS: true, KeepRoots: 4}
	}

	pub, err := NewWithTCP("127.0.0.1:0", skA, pubConf(filepath.Join(dir, "a")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck
	addr := pub.Node().TCP().Address()

	open := func() (*Publisher, *Subscriber) {
		host, err := NewWithTCP("127.0.0.1:0", skB, pubConf(hostDir))
		require.NoError(t, err)
		sub, err := NewSubscriberOnNode(host.Node(), pkA, SubConfig{StoreBacked: storeBacked})
		require.NoError(t, err)
		sub.SetPrefixes([]string{"msgs"})
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		require.NoError(t, sub.ConnectTCP(ctx, addr))
		return host, sub
	}
	host, sub := open()

	for _, dirName := range []string{"a", "b"} {
		for i := range 3 {
			require.NoError(t, pub.Put(fmt.Sprintf("msgs/%s/%d", dirName, i), []byte(dirName)))
		}
	}
	require.Eventually(t, func() bool {
		_, ok := sub.Get("msgs/b/2")
		return ok
	}, 15*time.Second, 20*time.Millisecond)

	// msgs/a stays unchanged in later Roots, so CXO skips it as held. msgs/b
	// changes, so a store-backed diff reads its lost node and walks in full.
	c := host.Node().Container()
	last, err := c.LastRoot(skycipher.PubKey(pkA), c.ActiveHead(skycipher.PubKey(pkA)))
	require.NoError(t, err)
	pack, err := c.Pack(last, Registry)
	require.NoError(t, err)
	var lost []skycipher.SHA256
	for _, name := range []string{"a", "b"} {
		h, ok := storedNodeAt(pack, rootHash(last), []string{"msgs", name})
		require.True(t, ok)
		lost = append(lost, h)
	}
	msgs, ok := storedNodeAt(pack, rootHash(last), []string{"msgs"})
	require.True(t, ok)
	var msgsNode TreeNode
	require.NoError(t, (&registry.Ref{Hash: msgs}).Value(pack, &msgsNode))
	var entryA skycipher.SHA256
	require.NoError(t, msgsNode.Children.Ascend(pack, func(_ int, h skycipher.SHA256) error {
		var entry TreeEntry
		val, err := pack.Get(h)
		require.NoError(t, err)
		_, err = encoder.DeserializeRaw(val, &entry)
		require.NoError(t, err)
		if entry.Name == "a" {
			entryA = h
		}
		return nil
	}))
	require.NotEqual(t, skycipher.SHA256{}, entryA)
	require.NoError(t, sub.Close())
	require.NoError(t, host.Close())

	store := storeOpen(t, hostDir)
	for _, h := range lost {
		require.NoError(t, store.DB().CXDS().Del(h))
	}
	if leaked {
		_, err := store.DB().CXDS().Inc(entryA, 5)
		require.NoError(t, err)
	}
	require.NoError(t, store.Close())

	host, sub = open()
	t.Cleanup(func() { _ = host.Close() }) //nolint:errcheck
	t.Cleanup(func() { _ = sub.Close() })  //nolint:errcheck
	require.NoError(t, pub.Put("msgs/b/3", []byte("b")))

	require.Eventually(t, func() bool {
		v, ok := sub.Get("msgs/a/1")
		_, okB := sub.Get("msgs/b/3")
		filled, fillErr := sub.FillState()
		return ok && string(v) == "a" && okB && filled && fillErr == nil
	}, 30*time.Second, 50*time.Millisecond, "the subscriber fetches the lost subtree again")
	var walked []string
	sub.Walk("msgs", func(path string, _ []byte) bool {
		walked = append(walked, path)
		return true
	})
	require.Len(t, walked, 7, "msgs/a and msgs/b in full")
}
