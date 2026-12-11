package pqidentity

import (
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// Rebuilding from the same seeds gives byte-identical content and the same ID.
func TestSeedsIdentityDeterministic(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	seeds, err := SeedsGenerate()
	require.NoError(t, err)
	require.True(t, seeds.RecoveryCurrent())
	seed, err := hex.DecodeString(seeds.RecoverySeed)
	require.NoError(t, err)
	require.Len(t, seed, pqbinding.RecoverySeedSize)

	a, err := seeds.Identity(sk)
	require.NoError(t, err)
	require.NoError(t, a.Binding.Verify())
	require.Equal(t, pk, a.Binding.PK)
	require.Equal(t, seeds.Recovery(), a.Binding.Recovery())

	// A JSON round trip, as through the config file.
	raw, err := json.Marshal(seeds)
	require.NoError(t, err)
	var reread Seeds
	require.NoError(t, json.Unmarshal(raw, &reread))
	b, err := reread.Identity(sk)
	require.NoError(t, err)
	require.True(t, a.Binding.SameContent(b.Binding))
	require.Equal(t, a.Binding.ContentHash(), b.Binding.ContentHash())
	require.Equal(t, a.Binding.MLDSASignature, b.Binding.MLDSASignature)
	require.Equal(t, a.Binding.ID(), b.Binding.ID())
	require.Equal(t, a.Binding.MLKEMKey, b.MLKEMKey().EncapsulationKey().Bytes())

	unsigned, err := reread.Unsigned(pk)
	require.NoError(t, err)
	require.True(t, unsigned.SameContent(a.Binding))

	key, err := reread.RecoveryKeyFor(a.Binding.Recovery())
	require.NoError(t, err)
	require.Equal(t, a.Binding.Recovery(), key.Commitment())
}

func TestSeedsHiddenFromFormatting(t *testing.T) {
	seeds, err := SeedsGenerate()
	require.NoError(t, err)
	require.NoError(t, seeds.RecoveryRotate())
	older := seeds.RecoverySeedsOlder[0]
	for _, s := range []string{
		fmt.Sprint(seeds), fmt.Sprint(*seeds), fmt.Sprintf("%v %+v %#v %s", seeds, *seeds, *seeds, seeds),
		fmt.Sprintf("%v %+v %#v", older, older, older),
	} {
		require.NotContains(t, s, seeds.MLKEM)
		require.NotContains(t, s, seeds.MLDSA)
		require.NotContains(t, s, seeds.RecoverySeed)
		require.NotContains(t, s, older.Seed)
	}
}

func TestSeedsMalformed(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	seeds, err := SeedsGenerate()
	require.NoError(t, err)
	bad := *seeds
	bad.MLDSA = bad.MLDSA[:10]
	_, err = bad.Identity(sk)
	require.ErrorIs(t, err, ErrSeeds)
	bad = *seeds
	bad.MLKEM = "zz"
	_, err = bad.Identity(sk)
	require.ErrorIs(t, err, ErrSeeds)
}

// Rotating keeps the replaced recovery seed, so a rebind signed with it can
// still be sent, and dropping a spent one forgets it.
func TestSeedsRecoveryRotate(t *testing.T) {
	seeds, err := SeedsGenerate()
	require.NoError(t, err)
	first := seeds.Recovery()
	require.NoError(t, seeds.RecoveryRotate())
	require.NotEqual(t, first, seeds.Recovery())
	require.Len(t, seeds.RecoverySeedsOlder, 1)

	key, err := seeds.RecoveryKeyFor(first)
	require.NoError(t, err, "the older seed still answers for the first commitment")
	require.Equal(t, first, key.Commitment())
	_, err = seeds.RecoveryKeyFor(seeds.Recovery())
	require.NoError(t, err)

	seeds.RecoverySeedOlderDrop(first)
	require.Empty(t, seeds.RecoverySeedsOlder)
	_, err = seeds.RecoveryKeyFor(first)
	require.ErrorIs(t, err, ErrRecoverySeedMissing)

	for range recoverySeedsOlderMax + 3 {
		seeds.RecoverySeedOlderAdd(RecoverySeed{Seed: hex.EncodeToString([]byte(fmt.Sprint(len(seeds.RecoverySeedsOlder), first)))})
	}
	require.Len(t, seeds.RecoverySeedsOlder, recoverySeedsOlderMax)

	// A digest that matches but a seed that does not derive to it is refused.
	forged := Seeds{RecoveryAlgorithm: first.Algorithm, RecoveryDigest: first.Digest, RecoverySeed: seeds.RecoverySeed}
	_, err = forged.RecoveryKeyFor(first)
	require.ErrorIs(t, err, ErrRecoverySeedMissing)
}

// The recovery files a develop build wrote are read for migration into the
// config: those for this key, under both of their names, and nothing else.
func TestRecoveryFilesRead(t *testing.T) {
	dir := t.TempDir()
	pk, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	write := func(name string, owner cipher.PubKey) string {
		seed := make([]byte, mldsa.PrivateKeySize)
		copy(seed, name)
		key, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
		require.NoError(t, err)
		raw, err := json.Marshal(map[string]any{
			"note":            "Offline recovery key",
			"pk":              owner,
			"mldsa65_seed":    hex.EncodeToString(seed),
			"recovery_digest": pqbinding.Digest(sha256Of(key.PublicKey().Bytes())),
		})
		require.NoError(t, err)
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, raw, 0o600))
		return path
	}
	a := write(RecoveryFileName, pk)
	b := write("pq-recovery-"+pqbinding.Digest{7}.Hex()+".json", pk)
	write("pq-recovery-"+pqbinding.Digest{8}.Hex()+".json", other)
	write("pq-recovery-seed.json", pk)

	seeds, paths, skipped := RecoveryFilesRead(dir, pk)
	require.ErrorIs(t, skipped, ErrKeyMismatch)
	require.ElementsMatch(t, []string{a, b}, paths)
	require.Len(t, seeds, 2)
	for _, s := range seeds {
		require.Equal(t, pqbinding.RecoveryAlgorithmMLDSA65, s.Algorithm)
	}

	none, nonePaths, err := RecoveryFilesRead(filepath.Join(dir, "missing"), pk)
	require.NoError(t, err)
	require.Empty(t, none)
	require.Empty(t, nonePaths)
}

// A pq-identity.json from a develop build gives back its identity seeds,
// which still need a fresh recovery key.
func TestLegacyFileRead(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()
	seeds, err := SeedsGenerate()
	require.NoError(t, err)
	legacy := map[string]any{
		"mlkem768_seed":   seeds.MLKEM,
		"mldsa65_seed":    seeds.MLDSA,
		"recovery_digest": seeds.RecoveryDigest,
		"binding":         map[string]any{"label": "skywire-pq-binding-v1", "pk": pk, "timestamp": 1765000000},
	}
	raw, err := json.Marshal(legacy)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, LegacyFileName), raw, 0o600))

	got, err := LegacyFileRead(dir, pk)
	require.NoError(t, err)
	require.Equal(t, seeds.MLKEM, got.MLKEM)
	require.Equal(t, seeds.MLDSA, got.MLDSA)
	require.False(t, got.RecoveryCurrent())
	require.NoError(t, got.RecoveryRotate())
	require.True(t, got.RecoveryCurrent())
	a, err := seeds.Identity(sk)
	require.NoError(t, err)
	b, err := got.Identity(sk)
	require.NoError(t, err)
	require.Equal(t, a.Binding.MLDSAKey, b.Binding.MLDSAKey, "the identity keys stay")

	other, _ := cipher.GenerateKeyPair()
	_, err = LegacyFileRead(dir, other)
	require.ErrorIs(t, err, ErrKeyMismatch)

	_, err = LegacyFileRead(t.TempDir(), pk)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func sha256Of(b []byte) [32]byte { return sha256.Sum256(b) }
