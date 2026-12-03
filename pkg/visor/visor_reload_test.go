package visor

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestHypervisorCloseFreesAddrAndUsers runs the hypervisor part of a reload:
// the closed hypervisor must leave its HTTP address and users.db free for the
// one that replaces it.
func TestHypervisorCloseFreesAddrAndUsers(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := lis.Addr().String()
	require.NoError(t, lis.Close())

	dir := t.TempDir()
	conf := visorconfig.MakeConfig()
	conf.FillDefaults()
	conf.HTTPAddr = addr
	conf.DBPath = filepath.Join(dir, "users.db")

	first, err := NewHypervisor(conf, nil, nil)
	require.NoError(t, err)
	require.NoError(t, first.Enable(context.Background()))
	// Close straight after Enable, before the serve goroutine may have run.
	require.NoError(t, first.Close())

	// users.db held open makes the integrity probe wait 5s and then move the
	// file aside as corrupt, which loses the operator's login.
	start := time.Now()
	second, err := NewHypervisor(conf, nil, nil)
	require.NoError(t, err)
	require.Less(t, time.Since(start), 3*time.Second, "users.db was still locked")
	corrupt, err := filepath.Glob(conf.DBPath + ".corrupt.*")
	require.NoError(t, err)
	require.Empty(t, corrupt)

	require.NoError(t, second.Enable(context.Background()))
	defer func() { require.NoError(t, second.Close()) }()

	resp, err := http.Get("http://" + addr + "/") //nolint:noctx
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
}

// TestReloadSendsConfigToRun checks that Reload only hands the new config to
// the run that owns the visor, and does not block when a reload is pending.
func TestReloadSendsConfigToRun(t *testing.T) {
	want := &visorconfig.V1{}
	v := &Visor{opts: Options{
		LoadConfig:    func() (*visorconfig.V1, error) { return want, nil },
		reloadConfigs: make(chan *visorconfig.V1, 1),
	}}
	require.NoError(t, v.Reload())
	require.NoError(t, v.Reload())
	require.Same(t, want, <-v.opts.reloadConfigs)
	require.Empty(t, v.opts.reloadConfigs)

	require.Error(t, (&Visor{}).Reload())
}
