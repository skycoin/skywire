// Package arfeed tests that levels are dense and index-addressable, names spread across
// the key space, and buckets round-trip through the codec.
package arfeed

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// TestBucketIndicesMatchSortedPositions checks that Indices(pk) equals each segment's
// position in its sorted level, since readers fetch by that index.
func TestBucketIndicesMatchSortedPositions(t *testing.T) {
	// Check each level is a dense ascending run of Fanout names, then that a key's indices
	// address its own bucket.
	seen := make(map[string]bool, BucketCount)
	for i := range BucketCount {
		path := BucketPathAt(i)
		segs := strings.Split(path, "/")
		require.Len(t, segs, Levels)
		for _, s := range segs {
			require.Len(t, s, 1)
		}
		require.False(t, seen[path], "duplicate bucket path %s", path)
		seen[path] = true
	}
	require.Len(t, seen, BucketCount)

	for range 500 {
		pk, _ := cipher.GenerateKeyPair()
		segs, indices := Segments(pk), Indices(pk)
		require.Len(t, segs, Levels)
		for lvl := range segs {
			require.GreaterOrEqual(t, indices[lvl], 0)
			require.Less(t, indices[lvl], Fanout)
			// The index must be the segment's position among the sorted names.
			require.Equal(t, segs[lvl], fmt.Sprintf("%x", indices[lvl]))
		}
		require.True(t, seen[BucketPath(pk)], "%s addresses no published bucket", pk.Hex())
	}
}

// TestBucketsSpreadAcrossKeySpace guards KeyOffset. Naming buckets from hex[0:2] puts
// every compressed key in two buckets, making each lookup download the network.
func TestBucketsSpreadAcrossKeySpace(t *testing.T) {
	const n = 4000
	occupied := make(map[string]int)
	for range n {
		pk, _ := cipher.GenerateKeyPair()
		occupied[BucketPath(pk)]++
	}
	require.Greater(t, len(occupied), BucketCount*3/4,
		"bucket names must spread across the key space, got only %d distinct of %d",
		len(occupied), BucketCount)

	worst := 0
	for _, c := range occupied {
		if c > worst {
			worst = c
		}
	}
	// Uniform bucketing puts ~n/256 in a bucket; allow generous slack for the
	// tail of the multinomial while still failing hard on a degenerate split.
	require.Less(t, worst, 4*n/BucketCount+20,
		"worst-case bucket occupancy %d suggests the bucket key is not uniform", worst)
}

func TestBucketRoundTrip(t *testing.T) {
	pkA, _ := cipher.GenerateKeyPair()
	pkB, _ := cipher.GenerateKeyPair()

	peers := map[cipher.PubKey]*PeerBindings{
		pkA: {STCPR: &addrresolver.VisorData{RemoteAddr: "1.2.3.4:5000"}},
		pkB: {SUDPH: &addrresolver.VisorData{RemoteAddr: "5.6.7.8:6000", RemoteAddrV6: "[2001:db8::1]:6000"}},
	}
	blob, err := EncodeBucket(peers)
	require.NoError(t, err)

	got, err := DecodeBucket(blob)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "1.2.3.4:5000", got[pkA.Hex()].Get(types.STCPR).RemoteAddr)
	require.Nil(t, got[pkA.Hex()].Get(types.SUDPH))
	require.Equal(t, "[2001:db8::1]:6000", got[pkB.Hex()].Get(types.SUDPH).RemoteAddrV6)
}

// TestEncodeBucketIsDeterministic checks an unchanged bucket re-encodes identically, so
// republishing it is a wire no-op in CXO.
func TestEncodeBucketIsDeterministic(t *testing.T) {
	peers := map[cipher.PubKey]*PeerBindings{}
	for range 32 {
		pk, _ := cipher.GenerateKeyPair()
		peers[pk] = &PeerBindings{
			STCPR: &addrresolver.VisorData{RemoteAddr: "10.0.0.1:1"},
			WT:    &addrresolver.VisorData{RemoteAddr: "10.0.0.2:2"},
		}
	}
	first, err := EncodeBucket(peers)
	require.NoError(t, err)
	for range 5 {
		again, err := EncodeBucket(peers)
		require.NoError(t, err)
		require.Equal(t, first, again, "re-encode of unchanged content must be byte-identical")
	}
}

func TestDecodeBucketRejectsUnknownVersion(t *testing.T) {
	blob, err := EncodeBucket(nil)
	require.NoError(t, err)
	blob[0] = Version + 1
	_, err = DecodeBucket(blob)
	require.ErrorIs(t, err, ErrBadVersion)
}

func TestEmptyBucketDecodesToNothing(t *testing.T) {
	blob, err := EncodeBucket(nil)
	require.NoError(t, err)
	got, err := DecodeBucket(blob)
	require.NoError(t, err)
	require.Empty(t, got)
}

// A record with no binding at all is dropped rather than published as an empty
// object, so a reader never sees a peer it cannot dial.
func TestEmptyRecordsAreOmitted(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	blob, err := EncodeBucket(map[cipher.PubKey]*PeerBindings{pk: {}})
	require.NoError(t, err)
	got, err := DecodeBucket(blob)
	require.NoError(t, err)
	require.Empty(t, got)
}
