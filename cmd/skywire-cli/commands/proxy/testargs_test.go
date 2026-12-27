// Package skysocksc cmd/skywire-cli/commands/proxy/testargs_test.go c4-vis-cli
package skysocksc

import (
	"errors"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// appsStub is a visor with the apps in state.
type appsStub struct {
	visorapi.API
	state    map[string]*appserver.AppState
	settings visorapi.RouterSettings
	calls    []string
	polls    int
	startErr error
}

func (a *appsStub) StopApp(app string) error {
	a.calls = append(a.calls, "stop "+app)
	return nil
}

func (a *appsStub) StartApp(app string) error {
	a.calls = append(a.calls, "start "+app)
	return a.startErr
}

func (a *appsStub) App(app string) (*appserver.AppState, error) {
	state, ok := a.state[app]
	if !ok {
		return nil, errors.New("no such app")
	}
	if a.polls++; a.polls > 2 {
		state.DetailedStatus = "Running"
	}
	return state, nil
}

func (a *appsStub) AddApp(app, _ string) error {
	a.state[app] = &appserver.AppState{}
	return nil
}

func (a *appsStub) DeleteApp(app string) error { delete(a.state, app); return nil }

func (a *appsStub) SetAppArgs(app string, args []string) error {
	a.state[app].Args = args
	return nil
}

func (a *appsStub) DoCustomSetting(app string, set map[string]any) error {
	a.state[app].Args = []string{"--srv", set["--srv"].(string)}
	return nil
}

func (a *appsStub) GetRouterSettings() (visorapi.RouterSettings, error) { return a.settings, nil }
func (a *appsStub) SetExistingTPOnly(on bool) error                     { a.settings.ExistingTPOnly = on; return nil }
func (a *appsStub) SetForceLocalRoutes(on bool) error {
	a.settings.ForceLocalRoutes = on
	return nil
}
func (a *appsStub) Close() error { return nil }

func appRunning(args ...string) *appserver.AppState {
	state := &appserver.AppState{}
	state.Args, state.Status = args, appserver.AppStatusRunning
	return state
}

// The user's args come back exactly, in order, since rebuilding them through a
// map once put a flag's value in the wrong place.
func TestProxyTestSessionRestores(t *testing.T) {
	args := []string{"--srv", "one", "--standby-pool", "1", "--reconnect", "--addr", ":1080"}
	visor := &appsStub{state: map[string]*appserver.AppState{"skysocks-client": appRunning(args...)}}
	visor.settings.ForceLocalRoutes = true
	s := newProxyTestSession(&cobra.Command{}, clirpc.NewReconnector(visor, nil))
	require.NoError(t, s.limitRoutes(true, true))
	require.True(t, visor.settings.ExistingTPOnly)
	require.NoError(t, s.borrowApp("skysocks-client"))
	require.NoError(t, s.addTestApp("proxy-test-0", "skysocks-client"))
	visor.state["skysocks-client"].Args = []string{"--srv", "tested"}

	s.end()
	s.end()
	assert.Equal(t, args, visor.state["skysocks-client"].Args)
	assert.Equal(t, []string{"stop skysocks-client", "stop skysocks-client", "start skysocks-client"}, visor.calls)
	assert.NotContains(t, visor.state, "proxy-test-0")
	assert.False(t, visor.settings.ExistingTPOnly)
	assert.True(t, visor.settings.ForceLocalRoutes, "it was on before the test")
	assert.ErrorIs(t, s.call(func(visorapi.API) error { return nil }), errTestEnded)
}

// Running comes before the server is dialed, and a request then would fail.
func TestProxyTestStartWaitsForDial(t *testing.T) {
	state := appRunning()
	state.DetailedStatus = appserver.AppDetailedStatusStarting
	visor := &appsStub{state: map[string]*appserver.AppState{"proxy-test-0": state}}
	s := newProxyTestSession(&cobra.Command{}, clirpc.NewReconnector(visor, nil))
	defer s.end()
	require.NoError(t, proxyTestStart(s, proxyTestApp{name: "proxy-test-0", addr: ":1"}, cipher.PubKey{}))
	assert.Equal(t, 3, visor.polls)
}

func TestProxyTestPause(t *testing.T) {
	assert.Equal(t, 500*time.Millisecond, proxyTestPause(0, 2))
	assert.Equal(t, time.Duration(0), proxyTestPause(0, 1))
	assert.Equal(t, 20*time.Millisecond, proxyTestPause(20, 1))
}

// A server that ends the handshake is a failed proxy, not a lost visor.
func TestProxyTestGoesOnAfterEOF(t *testing.T) {
	visor := &appsStub{state: map[string]*appserver.AppState{}, startErr: rpc.ServerError("read handshake: EOF")}
	s := newProxyTestSession(&cobra.Command{}, clirpc.NewReconnector(visor, nil))
	defer s.end()
	apps := []proxyTestApp{{name: "proxy-test-0", addr: ":1"}}
	require.NoError(t, s.addTestApp(apps[0].name, "skysocks-client"))
	results, aborted := proxyTestAll(s, make([]proxyCandidate, 3), apps, func(string, ...any) {})
	assert.False(t, aborted)
	for _, r := range results {
		assert.Contains(t, r.Error, "read handshake: EOF")
	}
}
