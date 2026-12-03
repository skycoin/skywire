//go:build !js

package visor

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// offlineHypervisorConfig loads a visor config with a hypervisor whose
// deployment services are on a key no dmsg server knows, and whose local
// listeners use free ports and a temp dir. It cannot reach the network or
// collide with a visor running on this machine. loads counts the calls.
func offlineHypervisorConfig(t *testing.T, loads *atomic.Int32) func() (*visorconfig.V1, error) {
	t.Helper()
	dir := t.TempDir()
	deadPK, _ := cipher.GenerateKeyPair()
	dead := "dmsg://" + deadPK.Hex() + ":80"
	deadAddr := freeLoopbackAddr(t)
	cliAddr := freeLoopbackAddr(t)
	hvAddr := freeLoopbackAddr(t)
	deskAddr := freeLoopbackAddr(t)
	stcpAddr := freeLoopbackAddr(t)
	appAddr := freeLoopbackAddr(t)
	_, sk := cipher.GenerateKeyPair()
	return func() (*visorconfig.V1, error) {
		loads.Add(1)
		common, err := visorconfig.NewCommon(logging.NewMasterLogger(), filepath.Join(dir, "skywire.json"), &sk)
		if err != nil {
			return nil, err
		}
		conf := visorconfig.MakeBaseConfig(common, false, &deployment.Services{
			DmsgDiscovery:      dead,
			TransportDiscovery: dead,
			AddressResolver:    dead,
			RouteFinder:        dead,
			ServiceDiscovery:   dead,
		}, nil)
		// Without a configured server the visor falls back to the production
		// dmsg servers. This one is a closed loopback port.
		conf.Dmsg.Servers = []*disc.Entry{{
			Static: deadPK,
			Server: &disc.Server{Address: deadAddr, AvailableSessions: 1},
		}}
		conf.LocalPath = dir
		conf.CLIAddr = cliAddr
		conf.RewardSystem = dead
		conf.RewardSystemDmsg = dead
		conf.GeoIP = ""
		conf.STCP.ListeningAddress = stcpAddr
		conf.Launcher.ServerAddr = appAddr
		conf.Launcher.BinPath = filepath.Join(dir, "apps")
		conf.Pty.CLIAddr = filepath.Join(dir, "pty.sock")
		conf.Transport.LogStore.Location = filepath.Join(dir, "transport_logs")
		hv := visorconfig.MakeConfig()
		hv.FillDefaults()
		hv.HTTPAddr = hvAddr
		hv.DeskAddr = deskAddr
		hv.DBPath = filepath.Join(dir, "users.db")
		hv.Enable = true
		conf.Hypervisor = &hv
		return conf, nil
	}
}

// TestRunReloadStartsNextVisor sends Reload to a visor that run started and
// checks that run closes it and starts the next visor with a freshly loaded
// config, in the same call. Without dmsg the visor stays in startup, which is
// also when an early Reload has to work.
func TestRunReloadStartsNextVisor(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a visor")
	}
	var loads atomic.Int32
	loadConf := offlineHypervisorConfig(t, &loads)
	conf, err := loadConf()
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- run(ctx, conf, Options{LoadConfig: loadConf}) }()

	var first visorapi.API
	require.Eventually(t, func() bool {
		first = visorapi.LocalAPI()
		return first != nil
	}, time.Minute, 50*time.Millisecond, "visor did not register its API")
	gen := visorapi.LocalAPIGeneration()

	require.NoError(t, first.Reload())
	// The old visor unregisters its API on close, the next one registers.
	require.Eventually(t, func() bool {
		return visorapi.LocalAPIGeneration() >= gen+2 && visorapi.LocalAPI() != nil
	}, 2*time.Minute, 50*time.Millisecond, "no new visor after Reload")
	require.Equal(t, int32(2), loads.Load())

	cancel()
	select {
	case err := <-runErr:
		require.NoError(t, err)
	case <-time.After(2 * time.Minute):
		t.Fatal("run did not return after its context ended")
	}
	require.Nil(t, visorapi.LocalAPI())
}
