// Package clivpn cmd/skywire-cli/commands/vpn/start_test.go c4-vis-cli
package clivpn

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type settingsStub struct {
	visorapi.API
	settings visorapi.RouterSettings
	sets     int
}

func (s *settingsStub) GetRouterSettings() (visorapi.RouterSettings, error) { return s.settings, nil }

func (s *settingsStub) SetExistingTPOnly(on bool) error {
	s.settings.ExistingTPOnly = on
	s.sets++
	return nil
}

func (s *settingsStub) SetForceLocalRoutes(on bool) error {
	s.settings.ForceLocalRoutes = on
	s.sets++
	return nil
}

func TestLimitRoutes(t *testing.T) {
	visor := &settingsStub{settings: visorapi.RouterSettings{ForceLocalRoutes: true}}
	link := clirpc.NewReconnector(pflag.NewFlagSet("", pflag.ContinueOnError), visor)
	restore, err := limitRoutes(link, true, true)
	require.NoError(t, err)
	require.True(t, visor.settings.ExistingTPOnly)
	restore()
	restore()
	require.False(t, visor.settings.ExistingTPOnly)
	require.True(t, visor.settings.ForceLocalRoutes, "it was on before")
	require.Equal(t, 4, visor.sets)

	restore, err = limitRoutes(link, false, false)
	require.NoError(t, err)
	restore()
	require.Equal(t, 4, visor.sets, "without the flags nothing is touched")
}

func TestVPNDialed(t *testing.T) {
	state := &appserver.AppState{}
	state.Status = appserver.AppStatusRunning
	for detail, want := range map[string]bool{"": true, "Running": true, "Starting": false, "Connecting": false} {
		state.DetailedStatus = detail
		require.Equal(t, want, vpnDialed(state), detail)
	}
}
