// Package cliconfig cmd/skywire-cli/commands/config/gen_regen_unflagged_test.go c4-vis-cli
package cliconfig

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestRegenKeepsUnflaggedSettings(t *testing.T) {
	restoreConf := conf
	t.Cleanup(func() { conf = restoreConf })
	pk, _ := cipher.GenerateKeyPair()
	old := &visorconfig.V1{
		HypervisorRPCRestricted: true,
		SurveyClientSK:          "key",
		GCTraceSamples:          7,
		LogServer:               &visorconfig.LogServer{LocalDisabled: true},
		Skymail:                 &visorconfig.SkymailConfig{Enable: true},
		STCP:                    &network.STCPConfig{PKTable: map[cipher.PubKey]string{pk: "10.0.0.2:7777"}},
		Dmsgscp:                 &visorconfig.Dmsgscp{Whitelist: []cipher.PubKey{pk}},
		Stats:                   &visorconfig.Stats{Disabled: true, CXOPublishWindow: 3},
		CoinNodes:               []visorconfig.CoinNodeConfig{{LocalAddr: "127.0.0.1:6420", Whitelist: []cipher.PubKey{pk}}},
	}
	conf = &visorconfig.V1{
		LogServer: &visorconfig.LogServer{LocalAddr: "localhost:8002"},
		STCP:      &network.STCPConfig{},
		CoinNodes: []visorconfig.CoinNodeConfig{{LocalAddr: "127.0.0.1:6420"}},
	}
	keepUnflaggedSettings(old)
	require.True(t, conf.HypervisorRPCRestricted)
	require.Equal(t, "key", conf.SurveyClientSK)
	require.Equal(t, 7, conf.GCTraceSamples)
	require.True(t, conf.LogServer.LocalDisabled)
	require.Equal(t, "localhost:8002", conf.LogServer.LocalAddr)
	require.True(t, conf.Skymail.Enable)
	require.Equal(t, "10.0.0.2:7777", conf.STCP.PKTable[pk])
	require.Equal(t, []cipher.PubKey{pk}, conf.Dmsgscp.Whitelist)
	require.Equal(t, []cipher.PubKey{pk}, conf.CoinNodes[0].Whitelist)
	require.Equal(t, 3, conf.Stats.CXOPublishWindow)
	require.False(t, conf.Stats.Disabled, "--no-stats has a flag, which decides")

	conf = &visorconfig.V1{}
	keepUnflaggedSettings(&visorconfig.V1{Stats: &visorconfig.Stats{Disabled: true}})
	require.Nil(t, conf.Stats)
}

func TestRegenKeepsLANDmsgServerKey(t *testing.T) {
	restoreRegen, restoreOld := regenerate, oldConfCache
	t.Cleanup(func() { regenerate, oldConfCache = restoreRegen, restoreOld })
	pk, sk := cipher.GenerateKeyPair()
	newPK, newSK := cipher.GenerateKeyPair()
	built := &visorconfig.LANDmsgServerConf{Enable: true, Port: 8082, PK: newPK, SK: newSK}
	oldConfCache = &visorconfig.V1{Hypervisor: &visorconfig.HypervisorConfig{LANDmsgServer: &visorconfig.LANDmsgServerConf{PK: pk, SK: sk, MaxSessions: 9}}}

	regenerate = false
	require.Equal(t, newPK, keepLANDmsgServer(built).PK)
	regenerate = true
	kept := keepLANDmsgServer(built)
	require.Equal(t, pk, kept.PK)
	require.Equal(t, sk, kept.SK)
	require.Equal(t, 9, kept.MaxSessions)
	require.False(t, kept.Enable, "a server turned off by hand stays off")
	require.Equal(t, 8082, kept.Port, "the port has a flag, which decides")
}

func TestAppArgsForCommand(t *testing.T) {
	for _, c := range []struct{ kept, built, want []string }{
		{[]string{"--addr", ":8001"}, []string{"app", "skychat", "--addr", ":1"}, []string{"app", "skychat", "--addr", ":8001"}},
		{[]string{"app", "skychat", "--addr", ":8001"}, []string{"--addr", ":1"}, []string{"--addr", ":8001"}},
		{[]string{"app", "skysocks", "serve"}, nil, []string{}},
		{[]string{"app", "skysocks", "serve", "--whitelist", "x"}, []string{"app", "skysocks", "serve"}, []string{"app", "skysocks", "serve", "--whitelist", "x"}},
	} {
		require.Equal(t, c.want, append([]string{}, appArgsForCommand(c.kept, c.built)...))
	}
}

func TestChangeAppsConfigBooleans(t *testing.T) {
	c := &visorconfig.V1{Launcher: &visorconfig.Launcher{Apps: []appserver.AppConfig{
		{Name: "vpn-server", Args: []string{"--whitelist", "x", "--secure"}},
		{Name: "vpn-client", Args: []string{"--killswitch", "--srv", "y"}},
	}}}
	changeAppsConfig(c, "vpn-server", "--secure", "false")
	require.Equal(t, []string{"--whitelist", "x", "--secure=false"}, c.Launcher.Apps[0].Args)
	changeAppsConfig(c, "vpn-server", "--secure", "true")
	require.Equal(t, []string{"--whitelist", "x", "--secure"}, c.Launcher.Apps[0].Args)
	changeAppsConfig(c, "vpn-client", "--killswitch", "false")
	require.Equal(t, []string{"--srv", "y"}, c.Launcher.Apps[1].Args)
	changeAppsConfig(c, "vpn-client", "--srv", "z")
	require.Equal(t, []string{"--srv", "z"}, c.Launcher.Apps[1].Args)
}

func TestApplyFlagsToConfWritesFalse(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().Bool("servevpn", false, "")
	require.NoError(t, cmd.Flags().Parse([]string{"--servevpn=false"}))
	require.Equal(t, "VPNSERVER=false", applyFlagsToConf("#VPNSERVER=true", cmd))
	require.NoError(t, cmd.Flags().Parse([]string{"--servevpn"}))
	require.Equal(t, "VPNSERVER=true", applyFlagsToConf("#VPNSERVER=true", cmd))
}

func TestServicesConfigKeptWhenFetchFails(t *testing.T) {
	// The command exits, so only what it relies on is checked: an error, not an empty config.
	file := filepath.Join(t.TempDir(), "services-config.json")
	require.NoError(t, os.WriteFile(file, []byte("{}"), 0o600))
	require.NoError(t, servicesCmd.Flags().Set("no-rpc", "true"))
	saveEndpointFetchState(t)
	serviceConfURL = "http://127.0.0.1:1/" // nothing answers, also on a host with a network
	t.Cleanup(func() { require.NoError(t, servicesCmd.Flags().Set("no-rpc", "false")) })
	_, err := fetchServicesConf(servicesCmd.Flags())
	require.Error(t, err)
}
