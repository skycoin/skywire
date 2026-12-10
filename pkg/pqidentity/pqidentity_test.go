package pqidentity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// Rebuilding from the same seeds gives byte-identical content and the same ID.
func TestSeedsIdentityDeterministic(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	seeds, recoverySeed, err := SeedsGenerate()
	require.NoError(t, err)
	require.Len(t, recoverySeed, 32)

	a, err := seeds.Identity(sk)
	require.NoError(t, err)
	require.NoError(t, a.Binding.Verify())
	require.Equal(t, pk, a.Binding.PK)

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
}

func TestSeedsHiddenFromFormatting(t *testing.T) {
	seeds, _, err := SeedsGenerate()
	require.NoError(t, err)
	for _, s := range []string{fmt.Sprint(seeds), fmt.Sprint(*seeds), fmt.Sprintf("%v %+v %#v %s", seeds, *seeds, *seeds, seeds)} {
		require.NotContains(t, s, seeds.MLKEM)
		require.NotContains(t, s, seeds.MLDSA)
	}
}

func TestSeedsMalformed(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	seeds, _, err := SeedsGenerate()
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

func TestRecoveryFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	pk, _ := cipher.GenerateKeyPair()
	seeds, recoverySeed, err := SeedsGenerate()
	require.NoError(t, err)

	path := RecoveryFileFree(dir, seeds.RecoveryDigest)
	require.Equal(t, filepath.Join(dir, RecoveryFileName), path)
	require.NoError(t, RecoveryFileWrite(path, pk, recoverySeed))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	rk, err := RecoveryFileRead(path)
	require.NoError(t, err)
	require.Equal(t, pk, rk.PK)
	require.Equal(t, seeds.RecoveryDigest, rk.Digest)
	require.Equal(t, seeds.RecoveryDigest, pqbinding.RecoveryDigestOf(rk.Key.PublicKey().Bytes()))

	// A recovery file is never overwritten.
	require.Error(t, RecoveryFileWrite(path, pk, recoverySeed))
	other := RecoveryFileFree(dir, pqbinding.Digest{9})
	require.NotEqual(t, path, other)
	require.Contains(t, other, pqbinding.Digest{9}.Hex())
}

// A pq-identity.json from a develop build gives back its seeds.
func TestLegacyFileRead(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()
	seeds, _, err := SeedsGenerate()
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
	require.Equal(t, *seeds, *got)
	a, err := seeds.Identity(sk)
	require.NoError(t, err)
	b, err := got.Identity(sk)
	require.NoError(t, err)
	require.True(t, a.Binding.SameContent(b.Binding))

	other, _ := cipher.GenerateKeyPair()
	_, err = LegacyFileRead(dir, other)
	require.ErrorIs(t, err, ErrKeyMismatch)

	_, err = LegacyFileRead(t.TempDir(), pk)
	require.ErrorIs(t, err, os.ErrNotExist)
}
