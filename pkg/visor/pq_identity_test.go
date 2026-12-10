package visor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// pqVisorForTest writes a minimal config to dir and loads it the way the
// visor does at start.
func pqVisorForTest(t *testing.T, dir string, sk cipher.SecKey) *Visor {
	t.Helper()
	path := filepath.Join(dir, "skywire-config.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		common, err := visorconfig.NewCommon(nil, path, &sk)
		require.NoError(t, err)
		raw, err := json.MarshalIndent(&visorconfig.V1{Common: common, LocalPath: filepath.Join(dir, "local")}, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0o600))
	}
	conf, err := visorconfig.ReadFile(path)
	require.NoError(t, err)
	return &Visor{conf: conf}
}

func pqLogForTest() *logging.Logger { return logging.MustGetLogger("pq_identity_test") }

// First start makes seeds, writes them into the config and writes the
// recovery file beside it. Every later start rebuilds the same binding.
func TestPQIdentityLoadFirstStartThenRestart(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	v := pqVisorForTest(t, dir, sk)
	first := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, first)
	require.NoError(t, first.Verify())

	rk, err := pqidentity.RecoveryFileRead(filepath.Join(dir, pqidentity.RecoveryFileName))
	require.NoError(t, err)
	require.Equal(t, first.RecoveryDigest, rk.Digest)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, pqidentity.RecoveryFileName))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	raw, err := os.ReadFile(filepath.Join(dir, "skywire-config.json")) //nolint:gosec
	require.NoError(t, err)
	require.Contains(t, string(raw), `"pq_seeds"`)
	recoveryRaw, err := os.ReadFile(filepath.Join(dir, pqidentity.RecoveryFileName)) //nolint:gosec
	require.NoError(t, err)
	var rf struct {
		Seed string `json:"mldsa65_seed"`
	}
	require.NoError(t, json.Unmarshal(recoveryRaw, &rf))
	require.NotContains(t, string(raw), rf.Seed, "the recovery seed never goes in the config")

	for range 2 {
		again := pqVisorForTest(t, dir, sk).pqIdentityLoad(pqLogForTest())
		require.True(t, first.SameContent(again))
		require.Equal(t, first.ContentHash(), again.ContentHash())
	}
	matches, err := filepath.Glob(filepath.Join(dir, "pq-recovery*"))
	require.NoError(t, err)
	require.Len(t, matches, 1, "a restart writes no new recovery key")
}

// A pq-identity.json from a develop build moves into the config and is deleted.
func TestPQIdentityLoadMigratesLegacyFile(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()
	seeds, _, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	legacy, err := json.Marshal(map[string]any{
		"mlkem768_seed":   seeds.MLKEM,
		"mldsa65_seed":    seeds.MLDSA,
		"recovery_digest": seeds.RecoveryDigest,
		"binding":         map[string]any{"label": "skywire-pq-binding-v1", "pk": pk},
	})
	require.NoError(t, err)
	legacyPath := filepath.Join(dir, pqidentity.LegacyFileName)
	require.NoError(t, os.WriteFile(legacyPath, legacy, 0o600))

	v := pqVisorForTest(t, dir, sk)
	b := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, b)
	want, err := seeds.Identity(sk)
	require.NoError(t, err)
	require.True(t, want.Binding.SameContent(b), "the migrated binding uses the old seeds")
	require.NoFileExists(t, legacyPath)
	require.NoFileExists(t, filepath.Join(dir, pqidentity.RecoveryFileName), "migration makes no new recovery key")

	conf, err := visorconfig.ReadFile(filepath.Join(dir, "skywire-config.json"))
	require.NoError(t, err)
	require.Equal(t, *seeds, *conf.PQSeeds)
}

// An older recovery file beside a config without seeds is never overwritten.
func TestPQIdentityLoadKeepsOlderRecoveryFile(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	older := filepath.Join(dir, pqidentity.RecoveryFileName)
	require.NoError(t, os.WriteFile(older, []byte("older"), 0o600))
	b := pqVisorForTest(t, dir, sk).pqIdentityLoad(pqLogForTest())
	require.NotNil(t, b)
	raw, err := os.ReadFile(older) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "older", string(raw))
	_, err = pqidentity.RecoveryFileRead(filepath.Join(dir, "pq-recovery-"+b.RecoveryDigest.Hex()+".json"))
	require.NoError(t, err)
}

// A config that cannot be written keeps its seeds in memory.
func TestPQIdentityLoadReadOnlyConfig(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root unix user for a read-only file")
	}
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	v := pqVisorForTest(t, dir, sk)
	path := filepath.Join(dir, "skywire-config.json")
	require.NoError(t, os.Chmod(path, 0o400))
	b := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, b, "the binding is still published")
	require.NotNil(t, v.conf.PQSeeds)
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.False(t, strings.Contains(string(raw), "pq_seeds"))
}

// A stdin config with seeds uses them. One without seeds keeps fresh ones in
// memory and its recovery key in the local directory.
func TestPQIdentityLoadStdinConfig(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	seeds, _, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	common, err := visorconfig.NewCommon(nil, visorconfig.Stdin, &sk)
	require.NoError(t, err)
	common.PQSeeds = seeds
	v := &Visor{conf: &visorconfig.V1{Common: common}}
	b := v.pqIdentityLoad(pqLogForTest())
	want, err := seeds.Identity(sk)
	require.NoError(t, err)
	require.True(t, want.Binding.SameContent(b))

	local := t.TempDir()
	common, err = visorconfig.NewCommon(nil, visorconfig.Stdin, &sk)
	require.NoError(t, err)
	v = &Visor{conf: &visorconfig.V1{Common: common, LocalPath: local}}
	b = v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, b)
	_, err = pqidentity.RecoveryFileRead(filepath.Join(local, pqidentity.RecoveryFileName))
	require.NoError(t, err)
}
