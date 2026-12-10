package pqidentity

import (
	"crypto/mldsa"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

func TestFileLoadOrCreateThenReload(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()

	id, created, err := FileLoadOrCreate(dir, sk)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, pk, id.Binding.PK)
	require.NoError(t, id.Binding.Verify())

	if runtime.GOOS != "windows" {
		for _, name := range []string{KeyFileName, RecoveryFileName} {
			info, err := os.Stat(filepath.Join(dir, name))
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), name)
		}
	}

	again, created, err := FileLoadOrCreate(dir, sk)
	require.NoError(t, err)
	require.False(t, created)
	require.True(t, again.Binding.SameContent(id.Binding))
	require.Equal(t, id.Binding.Signature, again.Binding.Signature, "the stored binding is reused, not re-signed")
	require.Equal(t, id.Binding.ID(), again.Binding.ID())

	kem, err := again.MLKEMKey()
	require.NoError(t, err)
	require.Equal(t, id.Binding.MLKEMKey, kem.EncapsulationKey().Bytes())

	// The recovery file holds the key whose digest is bound, and the key file does not.
	raw, err := os.ReadFile(filepath.Join(dir, RecoveryFileName)) //nolint:gosec
	require.NoError(t, err)
	var rf recoveryFile
	require.NoError(t, json.Unmarshal(raw, &rf))
	seed, err := hex.DecodeString(rf.MLDSASeed)
	require.NoError(t, err)
	recovery, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	require.NoError(t, err)
	require.Equal(t, id.Binding.RecoveryDigest, pqbinding.RecoveryDigestOf(recovery.PublicKey().Bytes()))
	keyRaw, err := os.ReadFile(filepath.Join(dir, KeyFileName)) //nolint:gosec
	require.NoError(t, err)
	require.NotContains(t, string(keyRaw), rf.MLDSASeed)
}

func TestFileLoadOrCreateRefusesAnotherKey(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	_, _, err := FileLoadOrCreate(dir, sk)
	require.NoError(t, err)

	_, other := cipher.GenerateKeyPair()
	_, _, err = FileLoadOrCreate(dir, other)
	require.ErrorIs(t, err, ErrKeyMismatch)
}

func TestFileLoadOrCreateNeverOverwritesRecovery(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	require.NoError(t, os.WriteFile(filepath.Join(dir, RecoveryFileName), []byte("keep"), 0o600))
	_, _, err := FileLoadOrCreate(dir, sk)
	require.Error(t, err)
	raw, err := os.ReadFile(filepath.Join(dir, RecoveryFileName)) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "keep", string(raw))
	require.NoFileExists(t, filepath.Join(dir, KeyFileName))
}

func TestFileLoadOrCreateRefusesEditedSeed(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	_, _, err := FileLoadOrCreate(dir, sk)
	require.NoError(t, err)

	path := filepath.Join(dir, KeyFileName)
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var kf keyFile
	require.NoError(t, json.Unmarshal(raw, &kf))
	kf.MLDSASeed = hex.EncodeToString(make([]byte, mldsa.PrivateKeySize))
	raw, err = json.Marshal(kf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))

	_, _, err = FileLoadOrCreate(dir, sk)
	require.ErrorContains(t, err, "do not match")
}
