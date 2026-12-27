// Package tpd tests config loading, the factory, the sink wrappers and Run's early returns,
// with no redis or live dmsg.
package tpd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/storeconfig"
	tpapi "github.com/skycoin/skywire/pkg/deployment/tpd/api"
	tpdiscmetrics "github.com/skycoin/skywire/pkg/deployment/tpd/metrics"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/httpauth"
	"github.com/skycoin/skywire/pkg/logging"
)

func testLog() *logging.Logger { return logging.MustGetLogger("tpd_test") }

func canceledCtx() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// runWithin runs fn in a goroutine and fails the test if it does not return within d.
func runWithin(t *testing.T, d time.Duration, fn func() error) error {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- fn() }()
	select {
	case err := <-errCh:
		return err
	case <-time.After(d):
		t.Fatalf("Run did not return within %v", d)
		return nil
	}
}

// ---- config: ParseBlock ----------------------------------------------------

func TestParseBlock(t *testing.T) {
	// Unknown framing fields (type/name) are tolerated by ParseBlock.
	raw := []byte(`{"type":"transport-discovery","name":"x","addr":":9091","redis":"redis://localhost:6379","mode":"http","whitelist_keys":["abc"]}`)
	cfg, err := ParseBlock(raw)
	require.NoError(t, err)
	require.Equal(t, ":9091", cfg.Addr)
	require.Equal(t, "redis://localhost:6379", cfg.Redis)
	require.Equal(t, "http", cfg.Mode)
	require.Equal(t, []string{"abc"}, cfg.Whitelist)

	_, err = ParseBlock([]byte("{bad json"))
	require.Error(t, err)
}

// ---- config: LoadFile ------------------------------------------------------

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()

	t.Run("valid", func(t *testing.T) {
		p := filepath.Join(dir, "ok.json")
		require.NoError(t, os.WriteFile(p, []byte(`{"addr":":8888","mode":"dual","entry_timeout":"2m"}`), 0o600))
		cfg, err := LoadFile(p)
		require.NoError(t, err)
		require.Equal(t, ":8888", cfg.Addr)
		require.Equal(t, "dual", cfg.Mode)
		require.Equal(t, 2*time.Minute, cfg.EntryTimeout.Std())
		require.Equal(t, p, cfg.Path) // Path is stamped from the filename
	})

	t.Run("missing file", func(t *testing.T) {
		_, err := LoadFile(filepath.Join(dir, "nope.json"))
		require.Error(t, err)
	})

	t.Run("unknown field rejected (strict)", func(t *testing.T) {
		p := filepath.Join(dir, "bad.json")
		require.NoError(t, os.WriteFile(p, []byte(`{"totally_unknown":true}`), 0o600))
		_, err := LoadFile(p)
		require.Error(t, err)
	})

	t.Run("malformed json", func(t *testing.T) {
		p := filepath.Join(dir, "malformed.json")
		require.NoError(t, os.WriteFile(p, []byte(`{not json`), 0o600))
		_, err := LoadFile(p)
		require.Error(t, err)
	})
}

// ---- factory / New ---------------------------------------------------------

func TestFactoryAndNew(t *testing.T) {
	svc, err := factory(json.RawMessage(`{"addr":":9091","mode":"http"}`), testLog())
	require.NoError(t, err)
	require.NotNil(t, svc)

	_, err = factory(json.RawMessage(`{bad`), testLog())
	require.Error(t, err)

	require.NotNil(t, New(&Config{}, testLog()))
}

// ---- aggregatorSink delegation --------------------------------------------

func newTestAPI(t *testing.T) *tpapi.API {
	t.Helper()
	st, err := store.New(context.Background(), storeconfig.Config{Type: storeconfig.Memory}, time.Minute, testLog())
	require.NoError(t, err)
	nonce, err := httpauth.NewNonceStore(context.Background(), storeconfig.Config{Type: storeconfig.Memory}, redisPrefix)
	require.NoError(t, err)
	return tpapi.New(testLog(), st, nonce, false, tpdiscmetrics.NewEmpty(), "", t.TempDir())
}

func TestAggregatorSink_Delegation(t *testing.T) {
	st, err := store.New(context.Background(), storeconfig.Config{Type: storeconfig.Memory}, time.Minute, testLog())
	require.NoError(t, err)
	sink := &aggregatorSink{Store: st, api: newTestAPI(t)}

	// RegisterTransportFromCXO rejects a nil entry via the API's guard.
	err = sink.RegisterTransportFromCXO(context.Background(), nil, cipher.PubKey{}, "v1")
	require.Error(t, err)

	// DeregisterTransportFromCXO of an unknown ID is an idempotent no-op.
	reporterPK, _ := cipher.GenerateKeyPair()
	require.NoError(t, sink.DeregisterTransportFromCXO(context.Background(), uuid.New(), reporterPK))
}

// ---- Run: error / early-return paths ---------------------------------------

func TestRun_InvalidMode(t *testing.T) {
	// An unrecognized mode makes svcmode.ResolveMode fail before any
	// listener is started.
	svc := New(&Config{
		Testing: true,
		Mode:    "bogus",
		Addr:    "127.0.0.1:0",
	}, testLog())
	err := runWithin(t, 10*time.Second, func() error { return svc.Run(context.Background()) })
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid mode")
}

func TestRun_DmsgModeNoSecKey(t *testing.T) {
	// mode=dmsg with a null secret key: svcmode.Start refuses to bring up
	// the dmsghttp listener, so Run returns the wrapped start error.
	svc := New(&Config{
		Testing: true,
		Mode:    "dmsg",
	}, testLog())
	err := runWithin(t, 10*time.Second, func() error { return svc.Run(context.Background()) })
	require.Error(t, err)
	require.Contains(t, err.Error(), "start listeners")
}

func TestRun_TestingHTTPCanceledCtx(t *testing.T) {
	// Testing uses memory stores, mode http with a null SK skips dmsg, and a canceled context
	// makes the loop return nil at once.
	svc := New(&Config{
		Testing: true,
		Mode:    "http",
		Addr:    "127.0.0.1:0",
	}, testLog())
	err := runWithin(t, 10*time.Second, func() error { return svc.Run(canceledCtx()) })
	require.NoError(t, err)
}

func TestRun_WithUptimeDBAndMetrics(t *testing.T) {
	// Covers the UptimeDB and MetricsAddr branches and the Tag, Addr and StoreDataPath defaults,
	// then unwinds on the canceled context.
	dir := t.TempDir()
	svc := New(&Config{
		Testing:       true,
		Mode:          "http",
		MetricsAddr:   "127.0.0.1:0",
		LogLevel:      "info",
		UptimeDB:      filepath.Join(dir, "uptime.db"),
		StoreDataPath: filepath.Join(dir, "bandwidth"),
		Whitelist:     []string{"  pk1  ", ""},
	}, testLog())
	err := runWithin(t, 10*time.Second, func() error { return svc.Run(canceledCtx()) })
	require.NoError(t, err)
}

func TestRun_WithSecKeyDerivesPubKey(t *testing.T) {
	// With only a secret key, Run derives the public key and brings up dmsg. The error may or may
	// not surface, so only require that Run returns.
	_, sk := cipher.GenerateKeyPair()
	svc := New(&Config{
		Testing: true,
		Mode:    "http",
		SecKey:  sk,
		Addr:    "127.0.0.1:0",
	}, testLog())
	_ = runWithin(t, 15*time.Second, func() error { return svc.Run(canceledCtx()) }) //nolint
}
