package visor

import (
	"context"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/disc/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/api"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	dmsgspec "github.com/skycoin/skywire/pkg/dmsg/dmsgc/spec"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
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
	return &Visor{conf: conf, initLock: new(sync.RWMutex)}
}

func pqLogForTest() *logging.Logger { return logging.MustGetLogger("pq_identity_test") }

// pqConfigSeedsWrite replaces the pq_seeds of the config in dir.
func pqConfigSeedsWrite(t *testing.T, dir string, seeds any) {
	t.Helper()
	path := filepath.Join(dir, "skywire-config.json")
	raw, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	m["pq_seeds"], err = json.Marshal(seeds)
	require.NoError(t, err)
	raw, err = json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
}

func pqConfigSeedsRead(t *testing.T, dir string) *pqidentity.Seeds {
	t.Helper()
	conf, err := visorconfig.ReadFile(filepath.Join(dir, "skywire-config.json"))
	require.NoError(t, err)
	return conf.PQSeeds
}

// First start makes seeds, the recovery seed among them, and writes them into
// the config. No recovery file is written. Every later start rebuilds the
// same binding.
func TestPQIdentityLoadFirstStartThenRestart(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	v := pqVisorForTest(t, dir, sk)
	first := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, first)
	require.NoError(t, first.Verify())
	require.Equal(t, pqbinding.RecoveryAlgorithmSLHDSASHA2192s, first.RecoveryAlgorithm)

	seeds := pqConfigSeedsRead(t, dir)
	require.NotNil(t, seeds)
	require.NotEmpty(t, seeds.RecoverySeed, "the recovery seed lives in the config")
	key, err := seeds.RecoveryKeyFor(first.Recovery())
	require.NoError(t, err)
	require.Equal(t, first.Recovery(), key.Commitment())

	for range 2 {
		again := pqVisorForTest(t, dir, sk).pqIdentityLoad(pqLogForTest())
		require.True(t, first.SameContent(again))
		require.Equal(t, first.ContentHash(), again.ContentHash())
	}
	matches, err := filepath.Glob(filepath.Join(dir, "pq-*"))
	require.NoError(t, err)
	require.Empty(t, matches, "no key file is written beside the config")
}

// A pq-identity.json from a develop build moves into the config and is
// deleted. Its ML-KEM and ML-DSA seeds stay, and it gets an SLH-DSA recovery key.
func TestPQIdentityLoadMigratesLegacyFile(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()
	seeds, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	legacy, err := json.Marshal(map[string]any{
		"mlkem768_seed":   seeds.MLKEM,
		"mldsa65_seed":    seeds.MLDSA,
		"recovery_digest": pqbinding.Digest{3},
		"binding":         map[string]any{"label": "skywire-pq-binding-v1", "pk": pk},
	})
	require.NoError(t, err)
	legacyPath := filepath.Join(dir, pqidentity.LegacyFileName)
	require.NoError(t, os.WriteFile(legacyPath, legacy, 0o600))

	b := pqVisorForTest(t, dir, sk).pqIdentityLoad(pqLogForTest())
	require.NotNil(t, b)
	want, err := seeds.Identity(sk)
	require.NoError(t, err)
	require.Equal(t, want.Binding.MLDSAKey, b.MLDSAKey, "the migrated binding uses the old seeds")
	require.Equal(t, want.Binding.MLKEMKey, b.MLKEMKey)
	require.Equal(t, pqbinding.RecoveryAlgorithmSLHDSASHA2192s, b.RecoveryAlgorithm)
	require.NoFileExists(t, legacyPath)

	stored := pqConfigSeedsRead(t, dir)
	require.Equal(t, seeds.MLKEM, stored.MLKEM)
	require.True(t, stored.RecoveryCurrent())
}

// mldsaRecoveryFileWrite writes a recovery file the way a develop build did.
func mldsaRecoveryFileWrite(t *testing.T, path string, pk cipher.PubKey, n byte) (seed string, digest pqbinding.Digest) {
	t.Helper()
	raw := make([]byte, mldsa.PrivateKeySize)
	raw[0] = n
	key, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), raw)
	require.NoError(t, err)
	digest = sha256.Sum256(key.PublicKey().Bytes())
	seed = hex.EncodeToString(raw)
	file, err := json.Marshal(map[string]any{"note": "Offline recovery key", "pk": pk, "mldsa65_seed": seed, "recovery_digest": digest})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, file, 0o600))
	return seed, digest
}

// A develop build left seeds without a recovery algorithm and its recovery
// files beside the config. The files move into the config, once, and are
// deleted. The seeds get an SLH-DSA recovery key. A file for another key stays.
func TestPQIdentityLoadMigratesRecoveryFiles(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()
	pqVisorForTest(t, dir, sk)
	seeds, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	pqConfigSeedsWrite(t, dir, map[string]any{"mlkem768_seed": seeds.MLKEM, "mldsa65_seed": seeds.MLDSA, "recovery_digest": pqbinding.Digest{4}})

	main := filepath.Join(dir, pqidentity.RecoveryFileName)
	mainSeed, mainDigest := mldsaRecoveryFileWrite(t, main, pk, 1)
	extra := filepath.Join(dir, "pq-recovery-"+pqbinding.Digest{5}.Hex()+".json")
	extraSeed, _ := mldsaRecoveryFileWrite(t, extra, pk, 2)
	other, _ := cipher.GenerateKeyPair()
	foreign := filepath.Join(dir, "pq-recovery-"+pqbinding.Digest{6}.Hex()+".json")
	mldsaRecoveryFileWrite(t, foreign, other, 3)

	v := pqVisorForTest(t, dir, sk)
	b := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, b)
	require.Equal(t, pqbinding.RecoveryAlgorithmSLHDSASHA2192s, b.RecoveryAlgorithm)
	require.NoFileExists(t, main)
	require.NoFileExists(t, extra)
	require.FileExists(t, foreign, "another key's recovery file is left alone")

	stored := pqConfigSeedsRead(t, dir)
	require.True(t, stored.RecoveryCurrent())
	var migrated []string
	for _, old := range stored.RecoverySeedsOlder {
		require.Equal(t, pqbinding.RecoveryAlgorithmMLDSA65, old.Algorithm)
		migrated = append(migrated, old.Seed)
		if old.Seed == mainSeed {
			require.Equal(t, mainDigest, old.Digest)
		}
	}
	require.ElementsMatch(t, []string{mainSeed, extraSeed}, migrated)

	// A restart migrates nothing again and rebuilds the same binding.
	again := pqVisorForTest(t, dir, sk).pqIdentityLoad(pqLogForTest())
	require.True(t, b.SameContent(again))
	require.Len(t, pqConfigSeedsRead(t, dir).RecoverySeedsOlder, 2)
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
// memory and writes no file.
func TestPQIdentityLoadStdinConfig(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	seeds, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	common, err := visorconfig.NewCommon(nil, visorconfig.Stdin, &sk)
	require.NoError(t, err)
	common.PQSeeds = seeds
	v := &Visor{conf: &visorconfig.V1{Common: common}, initLock: new(sync.RWMutex)}
	b := v.pqIdentityLoad(pqLogForTest())
	want, err := seeds.Identity(sk)
	require.NoError(t, err)
	require.True(t, want.Binding.SameContent(b))

	local := t.TempDir()
	common, err = visorconfig.NewCommon(nil, visorconfig.Stdin, &sk)
	require.NoError(t, err)
	v = &Visor{conf: &visorconfig.V1{Common: common, LocalPath: local}, initLock: new(sync.RWMutex)}
	b = v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, b)
	require.NotNil(t, v.conf.PQSeeds)
	entries, err := os.ReadDir(local)
	require.NoError(t, err)
	require.Empty(t, entries)
}

// pqDiscoveryForTest is the visor's view of a real dmsg discovery API over HTTP.
type pqDiscoveryForTest struct {
	dc        disc.APIClient
	published *pqbinding.Binding
}

func (d *pqDiscoveryForTest) PQChain(ctx context.Context, pk cipher.PubKey) (*pqbinding.Chain, error) {
	return d.dc.(disc.PQChainReader).PQChain(ctx, pk)
}

func (d *pqDiscoveryForTest) PQRebind(ctx context.Context, r *pqbinding.Rebind) error {
	if err := d.dc.(disc.PQRebinder).PQRebind(ctx, r); err != nil {
		return err
	}
	d.published = r.Binding
	return nil
}

func (d *pqDiscoveryForTest) SetPQBinding(b *pqbinding.Binding)   { d.published = b }
func (d *pqDiscoveryForTest) SetPQBindingRefusedHook(func(error)) {}

func pqDiscoveryServerForTest(t *testing.T) *pqDiscoveryForTest {
	t.Helper()
	srv := httptest.NewServer(api.New(nil, store.NewMock(), metrics.NewEmpty(), true, false, true, "", "", 0).Handler)
	t.Cleanup(srv.Close)
	return &pqDiscoveryForTest{dc: disc.NewHTTP(srv.URL, srv.Client(), pqLogForTest())}
}

// pqPublish posts b in an entry for pk, as a visor's dmsg client does.
func (d *pqDiscoveryForTest) pqPublish(t *testing.T, pk cipher.PubKey, sk cipher.SecKey, b *pqbinding.Binding) {
	t.Helper()
	e := disc.NewClientEntry(pk, 0, nil)
	e.PQBinding = b
	require.NoError(t, e.Sign(sk))
	require.NoError(t, d.dc.PostEntry(context.Background(), e))
}

// The config lost its ML-KEM and ML-DSA seeds but kept its recovery seed, so
// discovery holds a binding the visor no longer has. The visor rebinds by
// itself, keeps its ID, and is bound afterwards.
func TestPQBindingCheckRebindsWithRecoverySeedInConfig(t *testing.T) {
	dir := t.TempDir()
	pk, sk := cipher.GenerateKeyPair()
	d := pqDiscoveryServerForTest(t)

	v := pqVisorForTest(t, dir, sk)
	first := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, first)
	d.pqPublish(t, pk, sk, first)
	v.pqBinding = first
	require.Equal(t, pqCheckInterval, v.pqBindingCheck(context.Background(), d, pqLogForTest()))
	status := v.pqBindingStatus()
	require.Equal(t, visorapi.PQBindingStateBound, status.State)
	id := first.ID().Hex()
	require.Equal(t, id, status.ID)

	// Drop the ML-KEM and ML-DSA seeds and keep the recovery seed.
	seeds := pqConfigSeedsRead(t, dir)
	spent := seeds.Recovery()
	pqConfigSeedsWrite(t, dir, map[string]any{
		"recovery_digest": seeds.RecoveryDigest, "recovery_algorithm": seeds.RecoveryAlgorithm, "recovery_seed": seeds.RecoverySeed,
	})
	v = pqVisorForTest(t, dir, sk)
	fresh := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, fresh)
	require.False(t, fresh.SameContent(first))
	v.pqBinding = fresh

	require.Equal(t, pqCheckInterval, v.pqBindingCheck(context.Background(), d, pqLogForTest()))
	status = v.pqBindingStatus()
	require.Equal(t, visorapi.PQBindingStateBound, status.State, status.Reason)
	require.Equal(t, id, status.ID, "the ID is the hash of the first binding and survives the rebind")
	require.Equal(t, 1, status.Rebinds)

	chain, err := d.PQChain(context.Background(), pk)
	require.NoError(t, err)
	require.NoError(t, chain.Verify(first.ID()))
	require.True(t, chain.Current().SameContent(fresh))
	require.True(t, d.published.SameContent(fresh), "the new binding is published")

	stored := pqConfigSeedsRead(t, dir)
	require.NotEqual(t, spent, stored.Recovery())
	_, err = stored.RecoveryKeyFor(spent)
	require.ErrorIs(t, err, pqidentity.ErrRecoverySeedMissing, "the spent recovery seed is forgotten")
	_, err = stored.RecoveryKeyFor(chain.Current().Recovery())
	require.NoError(t, err, "the recovery seed the new binding commits to is in the config")

	// The next check finds the visor bound, under the same ID.
	require.Equal(t, pqCheckInterval, v.pqBindingCheck(context.Background(), d, pqLogForTest()))
	require.Equal(t, visorapi.PQBindingStateBound, v.pqBindingStatus().State)
	require.Equal(t, id, v.pqBindingStatus().ID)
}

// Discovery holds another binding committed to a recovery seed the config
// does not hold. The visor does not rebind and says so in its status.
func TestPQBindingCheckRebindDeclinedWithoutMatchingSeed(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	d := pqDiscoveryServerForTest(t)
	other, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	held, err := other.Identity(sk)
	require.NoError(t, err)
	d.pqPublish(t, pk, sk, held.Binding)

	v := pqVisorForTest(t, t.TempDir(), sk)
	own := v.pqIdentityLoad(pqLogForTest())
	require.NotNil(t, own)
	v.pqBinding = own
	require.Equal(t, pqCheckInterval, v.pqBindingCheck(context.Background(), d, pqLogForTest()))
	status := v.pqBindingStatus()
	require.Equal(t, visorapi.PQBindingStateRefused, status.State)
	require.Contains(t, status.Reason, "no recovery seed in the config matches")
	require.Equal(t, held.Binding.ID().Hex(), status.ID)

	chain, err := d.PQChain(context.Background(), pk)
	require.NoError(t, err)
	require.Empty(t, chain.Rebinds)
	require.True(t, chain.Current().SameContent(held.Binding), "discovery keeps its binding")
	require.Nil(t, d.published)
}

// The status shows in the health the hypervisor UI reads and in visor state.
func TestPQBindingStatusInHealthAndState(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	d := pqDiscoveryServerForTest(t)
	v := pqVisorForTest(t, t.TempDir(), sk)

	h, err := v.Health()
	require.NoError(t, err)
	require.Nil(t, h.PQBinding, "no status before dmsg starts")

	own := v.pqIdentityLoad(pqLogForTest())
	v.pqBinding = own
	v.pqBindingCheck(context.Background(), d, pqLogForTest())
	h, err = v.Health()
	require.NoError(t, err)
	require.Equal(t, visorapi.PQBindingStatePending, h.PQBinding.State, "discovery holds nothing yet")

	d.pqPublish(t, pk, sk, own)
	v.pqBindingCheck(context.Background(), d, pqLogForTest())
	v.conf.Dmsg, v.conf.Transport = &dmsgspec.DmsgConfig{}, &visorconfig.Transport{}
	v.conf.Routing, v.conf.Launcher = &visorconfig.Routing{}, &visorconfig.Launcher{}
	snap, err := v.StateSnapshotProjected([]string{visorapi.SelectHealth})
	require.NoError(t, err)
	require.NotNil(t, snap.Health)
	require.Equal(t, visorapi.PQBindingStateBound, snap.Health.PQBinding.State)
	require.Equal(t, own.ID().Hex(), snap.Health.PQBinding.ID)
	require.Equal(t, own.ContentHash().Hex(), snap.Health.PQBinding.Binding)

	raw, err := json.Marshal(snap.Health)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"pq_binding":{"state":"bound"`)
}
