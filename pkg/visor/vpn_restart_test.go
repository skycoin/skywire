// Package visor pkg/visor/vpn_restart_test.go c3-vis-core
package visor

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/vpn"
)

// Changing the server of a running vpn-client restarts it. The in-process
// client has no exec.Cmd env to carry over, so the restart dropped the
// vpnEnvMaker env and the client failed with "dmsg servers count is not provided".
func TestFunctionalVPNClientRestartKeepsEnv(t *testing.T) {
	defer appnet.ClearNetworkers()

	const tpd = "http://198.51.100.9:9091"
	srv, _ := cipher.GenerateKeyPair()
	apps := []appserver.AppConfig{{Name: skyenv.VPNClientName, Args: []string{"--srv", srv.Hex()}}}
	conf := &visorconfig.V1{
		Launcher:  &visorconfig.Launcher{Apps: apps},
		Transport: &visorconfig.Transport{Discovery: tpd},
	}

	var started appcommon.ProcConfig
	pm := &appserver.MockProcManager{}
	pm.On("ProcByName", skyenv.VPNClientName).Return(&appserver.Proc{}, true)
	pm.On("Stop", skyenv.VPNClientName).Return(nil)
	pm.On("Start", mock.AnythingOfType("appcommon.ProcConfig")).
		Run(func(args mock.Arguments) { started = args.Get(0).(appcommon.ProcConfig) }).
		Return(appcommon.ProcID(1), nil)

	dir := t.TempDir()
	log := logging.MustGetLogger("test")
	appL, err := launcher.NewLauncher(log, launcher.AppLauncherConfig{
		BinPath:   filepath.Join(dir, "bin"),
		LocalPath: filepath.Join(dir, "local"),
		Apps:      apps,
	}, nil, nil, pm)
	require.NoError(t, err)

	v := &Visor{conf: conf, log: log, appL: appL, procM: pm, tpM: &transport.Manager{}}
	require.NoError(t, v.RestartApp(skyenv.VPNClientName))
	require.Contains(t, started.ProcEnvs, vpn.TPDiscAddrEnvKey+"="+tpd,
		"the restarted vpn-client was not given the vpn env")
}
