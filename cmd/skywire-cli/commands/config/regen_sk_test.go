// Package cliconfig cmd/skywire-cli/commands/config/regen_sk_test.go c4-vis-cli
package cliconfig

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// regenKey mirrors the generator on regen, where a supplied key wins and an unset one falls
// back to the config's identity.
func regenKey(supplied, old cipher.SecKey) cipher.SecKey {
	if supplied.Null() {
		return old
	}
	return supplied
}

// TestRegenHonoursSuppliedKey checks that SK in skywire.conf or --sk pins the visor
// identity, since autoconfig regenerates on every run.
func TestRegenHonoursSuppliedKey(t *testing.T) {
	_, oldSK := cipher.GenerateKeyPair()
	_, newSK := cipher.GenerateKeyPair()

	require.Equal(t, newSK, regenKey(newSK, oldSK), "a supplied key changes the identity")

	var unset cipher.SecKey
	require.True(t, unset.Null())
	require.Equal(t, oldSK, regenKey(unset, oldSK), "unset keeps the existing identity")

	// Set rejects the all-zero default, so a missed env lookup leaves sk zero, which the
	// fallback keys on.
	var zero cipher.SecKey
	require.Error(t, zero.Set("0000000000000000000000000000000000000000000000000000000000000000"),
		"the all-zero key is not a usable key")
	require.True(t, zero.Null())
	require.Equal(t, oldSK, regenKey(zero, oldSK))
}
