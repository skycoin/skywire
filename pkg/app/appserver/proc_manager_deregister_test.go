package appserver

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
)

// TestDeregister_UnknownKey_NoPanic checks that an unknown key returns ErrNoSuchApp, as
// a nil *Proc dereference would crash the visor.
func TestDeregister_UnknownKey_NoPanic(t *testing.T) {
	m := &procManager{
		procsByKey: make(map[appcommon.ProcKey]*Proc),
	}

	require.NotPanics(t, func() {
		err := m.Deregister(appcommon.ProcKey{})
		require.ErrorIs(t, err, ErrNoSuchApp)
	})
}
