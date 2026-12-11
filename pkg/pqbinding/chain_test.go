package pqbinding

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func recoveryKeyForTest(t *testing.T) *RecoveryKey {
	t.Helper()
	seed, err := RecoverySeedGenerate()
	require.NoError(t, err)
	k, err := RecoveryKeyFromSeed(seed)
	require.NoError(t, err)
	return k
}

func TestRecoveryKeyFromSeedDeterministic(t *testing.T) {
	seed, err := RecoverySeedGenerate()
	require.NoError(t, err)
	a, err := RecoveryKeyFromSeed(seed)
	require.NoError(t, err)
	b, err := RecoveryKeyFromSeed(seed)
	require.NoError(t, err)
	require.Equal(t, a.PublicKey(), b.PublicKey())
	require.Len(t, a.PublicKey(), RecoveryKeySize)
	require.Equal(t, a.Commitment(), b.Commitment())
	require.Equal(t, RecoveryAlgorithmSLHDSASHA2192s, a.Commitment().Algorithm)

	_, err = RecoveryKeyFromSeed(seed[:10])
	require.Error(t, err)
}

// chainShared holds one chain per length, built once, since every rebind is
// an SLH-DSA signature of several seconds. Tests must not modify them.
var chainShared struct {
	mu     sync.Mutex
	chains map[int]*Chain
}

// chainForTest returns a chain of the given number of rebinds.
func chainForTest(t *testing.T, rebinds int) *Chain {
	t.Helper()
	chainShared.mu.Lock()
	defer chainShared.mu.Unlock()
	if c, ok := chainShared.chains[rebinds]; ok {
		return c
	}
	_, sk := cipher.GenerateKeyPair()
	k := newKeysForTest(t, sk)
	c := &Chain{Inception: k.binding(t)}
	for range rebinds {
		next := newKeysForTest(t, sk)
		r, err := RebindSign(k.recovery, c.Current(), next.binding(t))
		require.NoError(t, err)
		require.Len(t, r.RecoverySignature, RecoverySignatureSize)
		c.Rebinds = append(c.Rebinds, r)
		k = next
	}
	if chainShared.chains == nil {
		chainShared.chains = map[int]*Chain{}
	}
	chainShared.chains[rebinds] = c
	return c
}

// The ID is the hash of the inception binding, so it stays the same across
// rebinds while the current binding changes.
func TestChainIDUnchangedAcrossRebind(t *testing.T) {
	t.Parallel()
	c := chainForTest(t, 2)
	id := c.Inception.ID()
	require.Equal(t, id, c.ID())
	require.NoError(t, c.Verify(id))
	require.NotEqual(t, id, c.Current().ID(), "a rebound binding does not give the node's ID")
	require.False(t, c.Inception.SameContent(c.Current()))
}

func TestChainVerifyRefuses(t *testing.T) {
	t.Parallel()
	c := chainForTest(t, 2)
	id := c.ID()

	require.ErrorIs(t, (&Chain{}).Verify(id), ErrChainEmpty)
	require.ErrorIs(t, c.Verify(ID{1}), ErrChainID)

	swapped := &Chain{Inception: c.Inception, Rebinds: []*Rebind{c.Rebinds[1], c.Rebinds[0]}}
	require.ErrorIs(t, swapped.Verify(id), ErrRebindStale)

	skipped := &Chain{Inception: c.Inception, Rebinds: c.Rebinds[1:]}
	require.ErrorIs(t, skipped.Verify(id), ErrRebindStale)

	tampered := *c.Rebinds[0]
	tampered.RecoverySignature = bytes.Clone(tampered.RecoverySignature)
	tampered.RecoverySignature[100] ^= 1
	bad := &Chain{Inception: c.Inception, Rebinds: []*Rebind{&tampered, c.Rebinds[1]}}
	require.ErrorIs(t, bad.Verify(id), ErrRebindSignature)

	// Another key's rebind spliced in refuses on the key.
	other := chainForTest(t, 1)
	spliced := &Chain{Inception: c.Inception, Rebinds: []*Rebind{other.Rebinds[0]}}
	require.ErrorIs(t, spliced.Verify(id), ErrRebindPK)
}

func TestChainBinaryRoundTrip(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 2} {
		c := chainForTest(t, n)
		raw, err := c.MarshalBinary()
		require.NoError(t, err)
		// No field is sent twice: a rebind leaves out the hash it replaces.
		require.Len(t, raw, 1+bindingSize()+1+n*(bindingSize()+1+RecoveryKeySize+RecoverySignatureSize))

		var got Chain
		require.NoError(t, got.UnmarshalBinary(raw))
		require.NoError(t, got.Verify(c.ID()))
		require.True(t, got.Current().SameContent(c.Current()))
		require.Len(t, got.Rebinds, n)
		for i := range n {
			require.Equal(t, c.Rebinds[i].Replaced, got.Rebinds[i].Replaced)
		}

		require.ErrorIs(t, got.UnmarshalBinary(raw[:len(raw)-1]), ErrChainEncoding)
		require.ErrorIs(t, got.UnmarshalBinary(append(bytes.Clone(raw), 0)), ErrChainEncoding)
		require.ErrorIs(t, got.UnmarshalBinary(append([]byte{9}, raw[1:]...)), ErrChainEncoding)
	}
}

func TestChainJSONRoundTrip(t *testing.T) {
	t.Parallel()
	c := chainForTest(t, 1)
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	var got Chain
	require.NoError(t, json.Unmarshal(raw, &got))
	require.NoError(t, got.Verify(c.ID()))
}

// A build that predates the algorithm byte parses a v3 binding and ignores
// the new field, so an old visor can still read a new visor's entry.
func TestBindingParsesUnderTheV2Shape(t *testing.T) {
	b, _ := bindingForTest(t)
	raw, err := json.Marshal(b)
	require.NoError(t, err)
	var v2 struct {
		Label          string        `json:"label"`
		PK             cipher.PubKey `json:"pk"`
		MLKEMKey       []byte        `json:"mlkem768_key"`
		MLDSAKey       []byte        `json:"mldsa65_key"`
		RecoveryDigest Digest        `json:"recovery_digest"`
		Signature      cipher.Sig    `json:"signature"`
		MLDSASignature []byte        `json:"mldsa65_signature"`
	}
	require.NoError(t, json.Unmarshal(raw, &v2))
	require.Equal(t, b.PK, v2.PK)
	require.Equal(t, b.RecoveryDigest, v2.RecoveryDigest)
}
