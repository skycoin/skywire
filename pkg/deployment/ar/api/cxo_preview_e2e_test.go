// Package api tests the CXO publisher and Preview resolver end to end over native TCP.
// It lives here, not in arpreview, to use the unexported publisher constructor.
package api

import (
	"context"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxopreview"
	"github.com/skycoin/skywire/pkg/cxo/storeconfig"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/ar/arfeed"
	"github.com/skycoin/skywire/pkg/deployment/ar/arpreview"
	"github.com/skycoin/skywire/pkg/deployment/ar/store"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// maxLookupObjects caps the objects one lookup fetches. Scanning the bucket level would
// take hundreds, and subscribing would take the whole feed.
const maxLookupObjects = 12

func TestPreviewLookupIsFixedCostAndHoldsNothing(t *testing.T) {
	ctx := context.Background()
	log := logging.MustGetLogger("ar-preview-e2e")

	st, err := store.New(ctx, storeconfig.Config{Type: storeconfig.Memory}, time.Hour, log)
	require.NoError(t, err)

	// Deliberately far more peers than fit in one bucket: a scanning walk's
	// cost would scale with this number, an indexed walk's does not.
	const nPeers = 1000
	peers := make([]cipher.PubKey, 0, nPeers)
	for range nPeers {
		pk, _ := cipher.GenerateKeyPair()
		peers = append(peers, pk)
		require.NoError(t, st.Bind(ctx, types.STCPR, pk, addrresolver.VisorData{
			RemoteAddr: "203.0.113.7:7777",
			Port:       "7777", Addresses: []string{"203.0.113.7", "10.0.0.5"},
		}))
		require.NoError(t, st.Bind(ctx, types.SUDPH, pk, addrresolver.VisorData{
			RemoteAddr: "203.0.113.7:30000",
		}))
	}

	arPK, arSK := cipher.GenerateKeyPair()
	pub, err := treestore.NewWithTCP("127.0.0.1:0", arSK, treestore.PubConfig{
		InMemoryDB:  true,
		BatchWindow: 50 * time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck
	pub.SetAllowlist(nil)

	p := newBindingsCXOPublisher(pub, st, log, 50*time.Millisecond, time.Hour)
	t.Cleanup(func() { _ = p.Close() }) //nolint:errcheck

	_, readerSK := cipher.GenerateKeyPair()
	reader, err := cxopreview.NewTCP(readerSK, cxopreview.Config{Logger: log})
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() }) //nolint:errcheck

	gotPK, err := reader.ConnectTCP(pub.Node().TCP().Address())
	require.NoError(t, err)
	require.Equal(t, arPK, gotPK, "the publisher's node identity is the AR key")

	res := arpreview.NewWithReader(reader, arPK, log)

	// Wait for the first Root with the seeded peers. This also shows that a lookup against
	// an incomplete feed fails cheaply without hanging.
	target := peers[nPeers/2]
	var stats cxopreview.Stats
	deadline := time.Now().Add(60 * time.Second)
	for {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		rec, s, lerr := res.Bindings(lctx, target)
		cancel()
		if lerr == nil && rec != nil {
			stats = s
			require.NotNil(t, rec.Get(types.STCPR))
			require.NotNil(t, rec.Get(types.SUDPH))
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("target peer never appeared in the previewed feed: %v", lerr)
		}
		time.Sleep(100 * time.Millisecond)
	}

	t.Logf("preview lookup over %d peers: objects=%d bytes=%d elapsed=%s",
		nPeers, stats.Objects, stats.Bytes, stats.Elapsed)
	require.LessOrEqual(t, stats.Objects, maxLookupObjects,
		"a bucket lookup must be a fixed handful of fetches, not a scan")

	// Peers at both ends of the key space must cost the same as one in the
	// middle — that is what "independent of position" means.
	for _, pk := range []cipher.PubKey{peers[0], peers[1], peers[nPeers-1]} {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		vd, lerr := res.Resolve(lctx, string(types.STCPR), pk)
		cancel()
		require.NoErrorf(t, lerr, "resolving %s", pk)
		require.Equal(t, "203.0.113.7:7777", vd.RemoteAddr)
		require.LessOrEqual(t, res.LastStats().Objects, maxLookupObjects)
	}

	// An unknown peer is a clean, cheap miss the caller can fall through on.
	unknown, _ := cipher.GenerateKeyPair()
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, lerr := res.Resolve(lctx, string(types.STCPR), unknown)
	cancel()
	require.ErrorIs(t, lerr, arpreview.ErrNoEntry)
	require.LessOrEqual(t, res.LastStats().Objects, maxLookupObjects)

	// The claim everything else rests on: after all those lookups the reader
	// is subscribed to nothing.
	n := reader.Node()
	require.Empty(t, n.Feeds(), "preview must leave the reader subscribed to nothing")
	require.False(t, n.Sharing(skycipher.PubKey(arPK)),
		"the preview callback returned false, so the feed must not be subscribed")
}

// TestPreviewFallsBackOnASparseTree checks that a publisher with non-dense levels makes
// the reader binary search, not return a wrong record or a false miss.
func TestPreviewFallsBackOnASparseTree(t *testing.T) {
	ctx := context.Background()
	log := logging.MustGetLogger("ar-preview-sparse")

	arPK, arSK := cipher.GenerateKeyPair()
	pub, err := treestore.NewWithTCP("127.0.0.1:0", arSK, treestore.PubConfig{
		InMemoryDB:  true,
		BatchWindow: 50 * time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pub.Close() }) //nolint:errcheck
	pub.SetAllowlist(nil)

	// Publish ONLY the buckets that have content, so both levels are sparse.
	target, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	// A shared bucket would hold only the second key, about 1 run in 274.
	for arfeed.BucketPath(other) == arfeed.BucketPath(target) {
		other, _ = cipher.GenerateKeyPair()
	}
	for _, pk := range []cipher.PubKey{target, other} {
		blob, eerr := arfeed.EncodeBucket(map[cipher.PubKey]*arfeed.PeerBindings{
			pk: {STCPR: &addrresolver.VisorData{RemoteAddr: "198.51.100.9:1234"}},
		})
		require.NoError(t, eerr)
		require.NoError(t, pub.Put(arfeed.BucketPath(pk), blob))
	}
	require.NoError(t, pub.Flush())

	_, readerSK := cipher.GenerateKeyPair()
	reader, err := cxopreview.NewTCP(readerSK, cxopreview.Config{Logger: log})
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() }) //nolint:errcheck
	_, err = reader.ConnectTCP(pub.Node().TCP().Address())
	require.NoError(t, err)

	res := arpreview.NewWithReader(reader, arPK, log)
	deadline := time.Now().Add(30 * time.Second)
	for {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		vd, lerr := res.Resolve(lctx, string(types.STCPR), target)
		cancel()
		if lerr == nil {
			require.Equal(t, "198.51.100.9:1234", vd.RemoteAddr)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sparse-tree lookup never succeeded: %v", lerr)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// And a key whose bucket was never published is still a clean miss.
	absent, _ := cipher.GenerateKeyPair()
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, lerr := res.Resolve(lctx, string(types.STCPR), absent)
	cancel()
	require.Error(t, lerr)
}
