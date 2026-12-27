// Package cliconfig cmd/skywire-cli/commands/config/declared_app_args_test.go c4-vis-cli
package cliconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// regenApps regenerates a config with the kept args of each app, under a skywire.conf
// with the given text, and returns the args after it.
func regenApps(t *testing.T, env string, external bool, kept map[string][]string) map[string][]string {
	t.Helper()
	restoreRegen, restoreOld, restoreConf, restoreFile := regenerate, oldConfCache, conf, skyenvfile
	restoreExternal, restoreFlags, restoreURL := externalApps, genFlags, serviceConfURL
	t.Cleanup(func() {
		regenerate, oldConfCache, conf, skyenvfile = restoreRegen, restoreOld, restoreConf, restoreFile
		externalApps, genFlags = restoreExternal, restoreFlags
		refreshSkyenvDefaults(genConfigCmd.Flags())
		serviceConfURL = restoreURL // shared with config update
	})
	skyenvfile = filepath.Join(t.TempDir(), "skywire.conf")
	require.NoError(t, os.WriteFile(skyenvfile, []byte(env), 0600))
	refreshSkyenvDefaults(genConfigCmd.Flags())
	regenerate, externalApps, genFlags = true, external, nil

	old := make([]appserver.AppConfig, 0, len(kept))
	for name, args := range kept {
		old = append(old, appserver.AppConfig{Name: name, Args: args})
	}
	oldConfCache = &visorconfig.V1{Launcher: &visorconfig.Launcher{Apps: old}}
	conf = &visorconfig.V1{Launcher: &visorconfig.Launcher{}, Hypervisor: &visorconfig.HypervisorConfig{}}
	configureApps(logging.MustGetLogger("test"))
	after := map[string][]string{}
	for _, a := range conf.Launcher.Apps {
		after[a.Name] = a.Args
	}
	return after
}

func TestRegenAppliesDeclaredAppArgs(t *testing.T) {
	const daemonFiber = skyenv.SkycoinDaemonName + "-mdl"
	for _, c := range []struct {
		name, env, app string
		external       bool
		kept, want     string
	}{
		{"pair off", "SKYCHATPAIR=false", skyenv.SkychatName, false, "--addr :9001 --pair-enable --mine x", "--addr :9001 --mine x"},
		{"pair on already", "SKYCHATPAIR=true", skyenv.SkychatName, false, "--pair-enable --addr :9001", "--pair-enable --addr :9001"},
		{"portless", "SKYCHATPORTLESS=true", skyenv.SkychatName, false, "--addr :9001", "--addr :9001 --portless"},
		{"port again", "SKYCHATPORTLESS=false", skyenv.SkychatName, false, "--portless --pair-enable", "--pair-enable --addr " + skyenv.SkychatAddr},
		{"external keeps its port", "SKYCHATPORTLESS=true", skyenv.SkychatName, true, "app skychat --addr :9001", "app skychat --addr :9001"},
		{"wallet nodes", "SKYCOINWEBNODES=('http://a' 'http://b')", skyenv.SkycoinWebName, false, "--port 1 --node-url http://c --host h", "--port 1 --host h --node-url http://a --node-url http://b"},
		{"wallet nodes the same", "SKYCOINWEBNODES=('http://a' 'http://b')", skyenv.SkycoinWebName, false, "--node-url http://a --node-url=http://b --port 1", "--node-url http://a --node-url=http://b --port 1"},
		{"wallet address", "SKYCOINWEBADDR='127.0.0.1:9'", skyenv.SkycoinWebName, false, "--no-listen --node-url http://c", "--node-url http://c --host 127.0.0.1 --port 9"},
		{"wallet no port", "SKYCOINWEBADDR=none", skyenv.SkycoinWebName, false, "--host h --port 1 --node-url http://c", "--node-url http://c --no-listen"},
		{"wallet dir", "SKYCOINWEBWALLET=/new", skyenv.SkycoinWebName, false, "--wallet-dir=/old --port 1", "--wallet-dir /new --port 1"},
		{"router", "VPNROUTERLANIFC=eth9\nVPNROUTERWIFI=true\nVPNROUTERCHANNEL=36", skyenv.VPNRouterName, false, "--lan-ifc eth1 --band 5", "--lan-ifc eth9 --band 5 --channel 36 --wifi"},
		{"router wifi off", "VPNROUTERWIFI=false", skyenv.VPNRouterName, false, "--lan-ifc eth1 --wifi --ssid x", "--lan-ifc eth1 --ssid x"},
		{"daemon api sets", "SKYCOIND_API_SETS=READ", skyenv.SkycoinDaemonName, true, "skycoin daemon --enable-all-api-sets=true --log-level=info", "skycoin daemon --log-level=info --enable-api-sets READ"},
		{"daemon flags", "SKYCOIND_INSTANCES=('/x/mdl.toml')\nSKYCOIND_FLAGS='-launch-browser=false --peer a'", daemonFiber, true, "skycoin daemon --web-interface-port 7000 --peer b --mine", "skycoin daemon --web-interface-port 7000 --mine -launch-browser=false --peer a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			kept := map[string][]string{c.app: strings.Fields(c.kept)}
			once := regenApps(t, c.env, c.external, kept)[c.app]
			require.Equal(t, strings.Fields(c.want), once)
			require.Equal(t, once, regenApps(t, c.env, c.external, map[string][]string{c.app: once})[c.app], "a second regen changes nothing")
		})
	}
}

// Without a declared value every kept arg stays, also one that differs from the default.
func TestRegenKeepsUndeclaredAppArgs(t *testing.T) {
	internal := map[string][]string{
		skyenv.SkychatName:    {"--portless"},
		skyenv.SkycoinWebName: {"--no-listen", "--node-url", "http://c", "--wallet-dir=/old", "-x"},
		skyenv.VPNRouterName:  {"--wifi", "--ssid", "s", "--channel", "3", "--mesh-gateway"},
	}
	after := regenApps(t, "SKYCHAT=true\nSKYCHATPAIR=\nSKYCOINWEBNODES=('')\nVPNROUTER=true\n", false, internal)
	external := map[string][]string{
		skyenv.SkychatName:       {"app", "skychat", "--addr", ":9"},
		skyenv.SkycoinDaemonName: {"skycoin", "daemon", "--enable-api-sets=WALLET", "--mine"},
	}
	afterExternal := regenApps(t, "SKYCOIND=true\n", true, external)
	for name, args := range internal {
		require.Equal(t, args, after[name])
	}
	for name, args := range external {
		require.Equal(t, args, afterExternal[name])
	}
}

func TestHVAuthDeclaredWithoutHypervisor(t *testing.T) {
	restoreHV := hypervisor
	t.Cleanup(func() { hypervisor = restoreHV })
	for env, want := range map[string]bool{"HVAUTH=true": true, "HVAUTH=false": false, "": false} {
		regenApps(t, env, false, nil)
		require.False(t, hypervisor)
		require.Equal(t, want, conf.Hypervisor.EnableAuth, env)
	}
}

func TestBooleanFlagsReachTheTemplate(t *testing.T) {
	for flag, line := range flagToEnv {
		for _, value := range []string{"true", "false"} {
			cmd := &cobra.Command{}
			cmd.Flags().Bool(flag, false, "")
			require.NoError(t, cmd.Flags().Set(flag, value))
			want := strings.TrimSuffix(line, "true") + value
			require.Contains(t, strings.Split(applyFlagsToConf(envfileTemplate, cmd), "\n"), want, "--%s=%s", flag, value)
		}
	}
}

func TestUpdateResetKeepsTheNewValue(t *testing.T) {
	c := &visorconfig.V1{Launcher: &visorconfig.Launcher{Apps: []appserver.AppConfig{
		{Name: "vpn-client", Args: []string{"app", "vpn-client", "--srv", "old", "--killswitch"}},
		{Name: "skysocks", Args: []string{"--whitelist", "old"}},
	}}}
	resetAppsConfig(c, "vpn-client")
	require.Equal(t, []string{"app", "vpn-client"}, c.Launcher.Apps[0].Args)
	resetAppsConfig(c, "skysocks")
	require.Empty(t, c.Launcher.Apps[1].Args)
}

// updateConfig runs one config update command on a config file and returns the file after it.
func updateConfig(t *testing.T, cmd *cobra.Command, before *visorconfig.V1, flags ...string) (*visorconfig.V1, error) {
	t.Helper()
	restoreIn, restoreOut, restoreConf := input, output, conf
	file := filepath.Join(t.TempDir(), "skywire.json")
	_, sk := cipher.GenerateKeyPair()
	common, err := visorconfig.NewCommon(logging.NewMasterLogger(), file, &sk)
	require.NoError(t, err)
	before.Common = common
	require.NoError(t, before.Flush())
	input, output = file, file
	defer func() {
		input, output, conf = restoreIn, restoreOut, restoreConf
		for i := 0; i < len(flags); i += 2 {
			f := cmd.Flags().Lookup(flags[i])
			require.NoError(t, f.Value.Set(f.DefValue))
			f.Changed = false
		}
	}()
	for i := 0; i < len(flags); i += 2 {
		require.NoError(t, cmd.Flags().Set(flags[i], flags[i+1]))
	}
	if cmd.PreRunE != nil {
		if err := cmd.PreRunE(cmd, nil); err != nil {
			return nil, err
		}
	}
	cmd.Run(cmd, nil)
	after, err := visorconfig.ReadFile(file)
	require.NoError(t, err)
	return after, nil
}

func updatableConfig() *visorconfig.V1 {
	return &visorconfig.V1{LogLevel: "debug", Launcher: &visorconfig.Launcher{Apps: []appserver.AppConfig{
		{Name: "skysocks", Args: []string{"--whitelist", "old", "--mine"}},
	}}}
}

func TestUpdateLogLevel(t *testing.T) {
	after, err := updateConfig(t, updateCmd, updatableConfig(), "log-level", "warn")
	require.NoError(t, err)
	require.Equal(t, "warn", after.LogLevel)
	after, err = updateConfig(t, updateCmd, updatableConfig(), "set-minhop", "-1")
	require.NoError(t, err)
	require.Equal(t, "debug", after.LogLevel)
	_, err = updateConfig(t, updateCmd, updatableConfig(), "log-level", "loud")
	require.ErrorContains(t, err, "--log-level")
}

func TestUpdateResetThenSet(t *testing.T) {
	after, err := updateConfig(t, skySocksServerUpdateCmd, updatableConfig(), "reset", "true", "whitelist", "new")
	require.NoError(t, err)
	require.Equal(t, []string{"--whitelist", "new"}, after.Launcher.Apps[0].Args)
}
