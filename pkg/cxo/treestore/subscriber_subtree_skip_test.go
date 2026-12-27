// Package treestore pkg/cxo/treestore/subscriber_subtree_skip_test.go c2-net-cxo
package treestore

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A skipped subtree is not in the cache and its bytes never reach the store,
// and the superseded versions of the wanted one are still freed.
func TestSubscriberSubtreeSkip(t *testing.T) {
	const leafSize = 100_000
	body := func(day string, version int) []byte {
		return bytes.Repeat([]byte(fmt.Sprintf("%s-%04d.", day, version)), leafSize/16)
	}
	pk, sk := cipher.GenerateKeyPair()
	pub, err := NewWithTCP("127.0.0.1:0", sk, PubConfig{InMemoryDB: true, BatchWindow: 5 * time.Millisecond})
	require.NoError(t, err)
	defer pub.Close() //nolint:errcheck
	for d := 1; d <= 20; d++ {
		day := fmt.Sprintf("2026-12-%02d", d)
		require.NoError(t, pub.Put("metrics/day/"+day+"/part/0000", body(day, 0)))
	}
	require.NoError(t, pub.Flush())

	sub, err := NewSubscriberTCP("", pk, SubConfig{InMemoryDB: true, SubtreeSkip: func(name string) bool {
		return name >= "2026-12-01" && name < "2026-12-20"
	}})
	require.NoError(t, err)
	defer sub.Close() //nolint:errcheck
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.NoError(t, sub.ConnectAndWaitForRootTCP(ctx, pub.Node().TCP().Address()))

	const newest = "metrics/day/2026-12-20/part/0000"
	stored := func() int {
		size := 0
		require.NoError(t, sub.cxoNode.Container().DB().CXDS().Iterate(func(_ skycipher.SHA256, _ uint32, val []byte) error {
			size += len(val)
			return nil
		}))
		return size
	}
	count, _ := sub.CacheSizeAndSampleKeys(0)
	require.Equal(t, 1, count)
	require.Less(t, stored(), 2*leafSize)
	filled, fillErr := sub.FillState()
	require.True(t, filled)
	require.NoError(t, fillErr)

	for v := 1; v <= 5; v++ {
		want := body("2026-12-20", v)
		require.NoError(t, pub.Put(newest, want))
		require.NoError(t, pub.Flush())
		require.Eventually(t, func() bool {
			got, _ := sub.Get(newest)
			return bytes.Equal(got, want)
		}, 10*time.Second, 10*time.Millisecond)
	}
	require.Eventually(t, func() bool {
		sub.runCleanup()
		return stored() < 2*leafSize
	}, 10*time.Second, 50*time.Millisecond)
	_, fillErr = sub.FillState()
	require.NoError(t, fillErr)
}
