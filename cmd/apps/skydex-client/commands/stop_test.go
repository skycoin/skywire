// Package commands cmd/apps/skydex-client/commands/stop_test.go c4-app-wallet
package commands

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// The engine returns nil for a UI port it could not bind, which is not a normal stop.
func TestEngineStopError(t *testing.T) {
	require.Error(t, engineStopError(nil))
	cause := errors.New("bind")
	require.ErrorIs(t, engineStopError(cause), cause)
}
