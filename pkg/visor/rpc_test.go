// Package visor pkg/visor/rpc_test.go c3-vis-core
package visor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func baseConfig(t *testing.T) *visorconfig.V1 {
	cc, err := visorconfig.NewCommon(nil, visorconfig.Stdin, nil)
	var services *visorconfig.Services
	require.NoError(t, err)
	return visorconfig.MakeBaseConfig(cc, true, services, nil)
}

func TestHealth(t *testing.T) {
	t.Run("Report all the services as available", func(t *testing.T) {
		c := baseConfig(t)
		c.Transport = &visorconfig.Transport{
			Discovery: "foo",
		}
		c.Routing = &visorconfig.Routing{
			RouteFinder:     "foo",
			RouteSetupNodes: []cipher.PubKey{c.PK},
		}

		v := &Visor{
			conf: c,
			tpM: &transport.Manager{
				Conf: &transport.ManagerConfig{
					DiscoveryClient: transport.NewDiscoveryMock(),
				},
			},
			isServicesHealthy: newInternalHealthInfo(),
		}
		v.isServicesHealthy.init()

		rpc := &RPC{visor: v, log: logging.New()}
		// mock initUptimeHeartbeat
		v.isServicesHealthy.set()
		h := &visorapi.HealthInfo{}
		err := rpc.Health(nil, h)
		require.NoError(t, err)

		assert.Equal(t, "healthy", h.ServicesHealth)
	})

	t.Run("Report as connecting", func(t *testing.T) {
		c := baseConfig(t)
		c.Routing = &visorconfig.Routing{}

		v := &Visor{
			conf: c,
			tpM: &transport.Manager{
				Conf: &transport.ManagerConfig{},
			},
			isServicesHealthy: newInternalHealthInfo(),
		}

		v.isServicesHealthy.init()
		rpc := &RPC{visor: v, log: logging.New()}
		h := &visorapi.HealthInfo{}
		err := rpc.Health(nil, h)
		require.NoError(t, err)

		assert.Equal(t, "connecting", h.ServicesHealth)
	})

}

func TestUptime(t *testing.T) {
	rpc := &RPC{visor: &Visor{startedAt: time.Now()}, log: logging.New()}
	time.Sleep(time.Second)

	var res float64
	err := rpc.Uptime(nil, &res)
	require.NoError(t, err)

	assert.GreaterOrEqual(t, res, 1.0)
}

// TestApp_NilLauncherNoPanic checks that App() before the launcher is wired returns an error
// instead of panicking the RPC handler (#85).
func TestApp_NilLauncherNoPanic(t *testing.T) {
	rpc := &RPC{visor: &Visor{}, log: logging.New()} // appL is nil
	name := "skysocks-client"
	var reply appserver.AppState

	require.NotPanics(t, func() {
		err := rpc.App(&name, &reply)
		require.ErrorIs(t, err, ErrAppLauncherNotAvailable)
	})
	// reply stays at its zero value (no crash, no bogus state).
	assert.Equal(t, appserver.AppState{}, reply)
}
