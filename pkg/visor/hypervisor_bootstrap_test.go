//go:build !js

// Package visor pkg/visor/hypervisor_bootstrap_test.go c3-vis-core
//
// The bootstrap-secret gate on account creation: with
// SKYWIRE_BOOTSTRAP_SECRET set, POST /api/create-account must refuse
// requests that do not carry the secret until the admin account
// exists, so a local app that reaches the loopback API first cannot
// take the visor over (security review of mobile 0.0.16, finding 5).
package visor

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func bootstrapTestHypervisor(t *testing.T) *Hypervisor {
	t.Helper()
	config := visorconfig.MakeConfig()
	config.EnableAuth = true
	config.FillDefaults()
	config.DBPath = filepath.Join(t.TempDir(), "users_test.db")
	hv, err := NewHypervisor(config, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = hv.users.Close() }) //nolint:errcheck
	return hv
}

func postCreateAccount(hv *Hypervisor, secret string) *httptest.ResponseRecorder {
	handler := hv.gateCreateAccount(hv.users.CreateAccount())
	req := httptest.NewRequest("POST", "/api/create-account", strings.NewReader(goodPayload))
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set(bootstrapAccountHeader, secret)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestGateCreateAccount(t *testing.T) {
	t.Run("no_env_var_no_gate", func(t *testing.T) {
		hv := bootstrapTestHypervisor(t)
		require.Equal(t, 200, postCreateAccount(hv, "").Code)
	})

	t.Run("wrong_or_missing_secret_refused", func(t *testing.T) {
		hv := bootstrapTestHypervisor(t)
		t.Setenv(bootstrapSecretEnv, "the-bootstrap-secret")
		require.Equal(t, 403, postCreateAccount(hv, "").Code)
		require.Equal(t, 403, postCreateAccount(hv, "not-the-secret").Code)
		require.False(t, hv.users.AdminExists())
	})

	t.Run("right_secret_creates_the_account", func(t *testing.T) {
		hv := bootstrapTestHypervisor(t)
		t.Setenv(bootstrapSecretEnv, "the-bootstrap-secret")
		require.Equal(t, 200, postCreateAccount(hv, "the-bootstrap-secret").Code)
		require.True(t, hv.users.AdminExists())
	})

	t.Run("gate_is_inert_once_admin_exists", func(t *testing.T) {
		hv := bootstrapTestHypervisor(t)
		t.Setenv(bootstrapSecretEnv, "the-bootstrap-secret")
		require.Equal(t, 200, postCreateAccount(hv, "the-bootstrap-secret").Code)
		// A second create without the secret reaches the handler,
		// which refuses the duplicate account on its own terms.
		code := postCreateAccount(hv, "").Code
		require.NotEqual(t, 403, code)
	})
}
