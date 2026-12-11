package visor

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestRedactTopLevelSK(t *testing.T) {
	in := []byte("{\n  \"version\": \"v1.0.0\",\n  \"sk\": \"deadbeef\",\n  \"pk\": \"00\",\n  \"dmsg\": {\n    \"sk\": \"nested-untouched\"\n  }\n}")
	out := string(redactSecrets(in))
	require.NotContains(t, out, "deadbeef")                  // top-level sk line removed
	require.Contains(t, out, "\"version\": \"v1.0.0\"")      // sibling fields intact
	require.Contains(t, out, "\"pk\": \"00\"")               // PK kept
	require.Contains(t, out, "\"sk\": \"nested-untouched\"") // deeper-indented sk left alone
}

// TestSetRuntimeConfig_SKRedactionRoundTrip verifies the secret key never leaves
// the process via GetRuntimeConfig, that an edit round-tripped from that redacted
// view preserves the real key on disk, and that editing the PK is rejected.
func TestSetRuntimeConfig_SKRedactionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skywire-config.json")

	_, sk := cipher.GenerateKeyPair()
	common, err := visorconfig.NewCommon(nil, path, &sk)
	require.NoError(t, err)
	conf := &visorconfig.V1{Common: common}

	initial, err := json.MarshalIndent(conf, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, initial, 0o600))

	v := &Visor{conf: conf}

	// GET: SK redacted, PK kept.
	got, err := v.GetRuntimeConfig()
	require.NoError(t, err)
	require.NotContains(t, string(got), sk.Hex(), "real SK must not be exposed")
	require.NotContains(t, string(got), "\"sk\":", "SK line must be removed, not decodable-blank")
	require.Contains(t, string(got), conf.PK.Hex(), "PK must be present")

	// SET the redacted view back (blank sk, unchanged pk): real SK preserved on disk.
	require.NoError(t, v.SetRuntimeConfig(got))
	onDisk, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Contains(t, string(onDisk), sk.Hex(), "real SK must be re-injected on save")

	// SET with a changed PK is rejected.
	_, otherSK := cipher.GenerateKeyPair()
	otherCommon, err := visorconfig.NewCommon(nil, path, &otherSK)
	require.NoError(t, err)
	tampered := bytes.Replace(got, []byte(conf.PK.Hex()), []byte(otherCommon.PK.Hex()), 1)
	err = v.SetRuntimeConfig(tampered)
	require.Error(t, err)
	require.Contains(t, err.Error(), "public key is not editable")
}

func TestRedactHostBridgeSecret(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	common, err := visorconfig.NewCommon(nil, filepath.Join(t.TempDir(), "c.json"), &sk)
	require.NoError(t, err)
	conf := &visorconfig.V1{Common: common, HostBridge: &visorconfig.HostBridgeConfig{
		Secret: "0123abcd", URL: "ws://127.0.0.1:3438/t", Forwards: []visorconfig.HostBridgeForwardConfig{},
	}}
	b, err := json.MarshalIndent(conf, "", "  ")
	require.NoError(t, err)
	out := redactSecrets(b)
	require.NotContains(t, string(out), "0123abcd")
	var back visorconfig.V1
	require.NoError(t, json.Unmarshal(out, &back), "the redacted config must stay valid JSON")
	require.Equal(t, "ws://127.0.0.1:3438/t", back.HostBridge.URL)
}

// The PQ seeds never leave the process through the runtime-config view, the
// rest of the view stays valid JSON, and a save of that view keeps the seeds.
func TestSetRuntimeConfig_PQSeedsRedactionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skywire-config.json")
	_, sk := cipher.GenerateKeyPair()
	common, err := visorconfig.NewCommon(nil, path, &sk)
	require.NoError(t, err)
	seeds, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	require.NoError(t, seeds.RecoveryRotate(), "an older recovery seed nests an array inside pq_seeds")
	common.PQSeeds = seeds
	conf := &visorconfig.V1{Common: common}
	initial, err := json.MarshalIndent(conf, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, initial, 0o600))
	v := &Visor{conf: conf}

	got, err := v.GetRuntimeConfig()
	require.NoError(t, err)
	for _, secret := range []string{seeds.MLKEM, seeds.MLDSA, seeds.RecoverySeed, seeds.RecoverySeedsOlder[0].Seed, "pq_seeds", "recovery_seed", sk.Hex()} {
		require.NotContains(t, string(got), secret)
	}
	var view map[string]any
	require.NoError(t, json.Unmarshal(got, &view), "the redacted view is still JSON")

	require.NoError(t, v.SetRuntimeConfig(got))
	reread, err := visorconfig.ReadFile(path)
	require.NoError(t, err)
	require.NotNil(t, reread.PQSeeds)
	require.Equal(t, *seeds, *reread.PQSeeds, "the seeds are re-injected on save")
}
