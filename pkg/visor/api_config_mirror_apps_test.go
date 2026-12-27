//go:build !js

package visor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/transport"
)

// newAppMirrorVisor has the given apps and a skywire.conf, and returns a reader of that file.
func newAppMirrorVisor(t *testing.T, skywireConf string, apps ...appserver.AppConfig) (*Visor, func() string) {
	t.Helper()
	conf, _ := newTestConfig(t)
	conf.Launcher.Apps = apps
	conf.Skyenv = filepath.Join(t.TempDir(), "skywire.conf")
	require.NoError(t, os.WriteFile(conf.Skyenv, []byte(skywireConf), 0o600))
	v := &Visor{ctx: t.Context(), conf: conf, log: logging.MustGetLogger("test"), appL: &launcher.AppLauncher{}, tpM: &transport.Manager{}}
	v.watchSkyenv()
	return v, func() string {
		b, err := os.ReadFile(conf.Skyenv)
		require.NoError(t, err)
		return string(b)
	}
}

func TestAppArgMirrorsAreValid(t *testing.T) {
	for _, m := range appArgMirrors {
		for _, args := range [][]string{nil, {"--no-listen"}} {
			_, err := autoconfigcmd.EditFor(m.flag, m.value(args, m.arg))
			require.NoError(t, err, m.app+" "+m.arg)
		}
		key, _ := autoconfigcmd.KeyFor(m.flag)
		require.NotEqual(t, "VPNROUTERPASSPHRASE", key, "a secret")
	}
}

// A key taken off a whitelist must not come back at the next autoconfig.
func TestAppWhitelistRemovalReachesSkyenv(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	for name, key := range map[string]string{skyenv.VPNServerName: "VPNSERVERWL", skyenv.SkysocksName: "PROXYSERVERWL"} {
		both := a.Hex() + "," + b.Hex()
		v, read := newAppMirrorVisor(t, key+"=('"+a.Hex()+"' '"+b.Hex()+"')\n",
			appserver.AppConfig{Name: name, Args: []string{"--whitelist", both}})
		require.NoError(t, v.SetAppWhitelist(name, b.Hex()))
		require.Equal(t, key+"=('"+b.Hex()+"')\n", read())
		require.NoError(t, v.SetAppWhitelist(name, ""))
		require.Equal(t, key+"=('')\n", read())
	}
}

func TestAppSettersReachSkyenv(t *testing.T) {
	server, _ := cipher.GenerateKeyPair()
	v, read := newAppMirrorVisor(t, "",
		appserver.AppConfig{Name: skyenv.VPNServerName},
		appserver.AppConfig{Name: skyenv.VPNClientName, Args: []string{"--killswitch"}},
		appserver.AppConfig{Name: skyenv.SkysocksClientName, Args: []string{"--addr", ":1080"}},
		appserver.AppConfig{Name: skyenv.VPNRouterName})
	require.NoError(t, v.SetAppSecure(skyenv.VPNServerName, false))
	require.NoError(t, v.SetAppNetworkInterface(skyenv.VPNServerName, "eth7"))
	require.NoError(t, v.SetAppKillswitch(skyenv.VPNClientName, false))
	require.NoError(t, v.SetAppPK(skyenv.VPNClientName, server))
	require.NoError(t, v.DoCustomSetting(skyenv.SkysocksClientName, map[string]any{"--srv": server.Hex()}))
	require.NoError(t, v.SetAppArgs(skyenv.VPNRouterName, []string{"--ssid", "mesh", "--passphrase", "secretpass"}))
	for _, line := range []string{"VPNSEVERSECURE='false'", "VPNSEVERNETIFC='eth7'", "VPNKS='false'",
		"ADDVPNPK='" + server.Hex() + "'", "PROXYCLIENTPK='" + server.Hex() + "'", "VPNROUTERSSID='mesh'"} {
		require.Contains(t, strings.Split(read(), "\n"), line)
	}
	require.NotContains(t, read(), "secretpass", "other users may read skywire.conf")
}

// Starting the client on another server must not turn its killswitch off.
func TestStartVPNClientKeepsOtherArgs(t *testing.T) {
	server, _ := cipher.GenerateKeyPair()
	v, read := newAppMirrorVisor(t, "VPNKS=true\n",
		appserver.AppConfig{Name: skyenv.VPNClientName, Args: []string{"--dns", "9.9.9.9", "--killswitch"}})
	v.conf.Transport.Discovery = "http://198.51.100.9:9091"
	require.ErrorIs(t, v.StartVPNClient(server), ErrProcNotAvailable)
	require.Equal(t, []string{"--dns", "9.9.9.9", "--killswitch", "--srv", server.Hex()}, v.conf.Launcher.Apps[0].Args)
	require.Contains(t, read(), "VPNKS=true\n")
}

func TestConfigSetNamesTheAppVariables(t *testing.T) {
	v, _ := newAppMirrorVisor(t, "", appserver.AppConfig{Name: skyenv.VPNServerName})
	set := func(args string) (key string, missing bool) {
		changes, err := v.SetConfigFields(map[string]json.RawMessage{"launcher.apps[vpn-server].args": json.RawMessage(args)})
		require.NoError(t, err)
		return changes[0].SkyenvKey, changes[0].SkyenvMissing
	}
	key, missing := set(`["--netifc","eth7","--secure=false"]`)
	require.Equal(t, "VPNSEVERSECURE, VPNSEVERNETIFC", key)
	require.False(t, missing)
	key, missing = set(`["--netifc","eth7","--secure=false","--other"]`)
	require.Empty(t, key)
	require.False(t, missing, "config gen keeps the other arguments")
}
