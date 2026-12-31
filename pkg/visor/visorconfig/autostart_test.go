package visorconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// The visor adds apps such as skymail to the launcher at runtime, outside the
// config's list. An autostart change must not drop them, and must reach them.
func TestUpdateAppAutostartKeepsRuntimeApps(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	cc, err := NewCommon(nil, filepath.Join(dir, "config.json"), &sk)
	require.NoError(t, err)
	conf := MakeBaseConfig(cc, true, nil, nil)
	conf.Launcher.Apps = []appserver.AppConfig{{Name: "skychat"}}

	pm := &appserver.MockProcManager{}
	pm.On("ErrorByName", mock.Anything).Return("", false)
	pm.On("ProcByName", mock.Anything).Return((*appserver.Proc)(nil), false)
	l, err := launcher.NewLauncher(logging.New(), launcher.AppLauncherConfig{
		BinPath:   filepath.Join(dir, "bin"),
		LocalPath: filepath.Join(dir, "local"),
		Apps:      []appserver.AppConfig{{Name: "skychat"}, {Name: "skymail"}},
	}, nil, nil, pm)
	require.NoError(t, err)

	require.NoError(t, conf.UpdateAppAutostart(l, "skychat", true))
	st, ok := l.AppState("skymail")
	require.True(t, ok, "a runtime app stays listed")
	require.False(t, st.AutoStart)
	st, _ = l.AppState("skychat")
	require.True(t, st.AutoStart)
	require.True(t, conf.Launcher.Apps[0].AutoStart)

	require.NoError(t, conf.UpdateAppAutostart(l, "skymail", true))
	st, _ = l.AppState("skymail")
	require.True(t, st.AutoStart, "a runtime app's autostart changes in the launcher")
}

// Any other config change resets the launcher, and must keep the runtime apps too.
func TestUpdateAppArgKeepsRuntimeApps(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	cc, err := NewCommon(nil, filepath.Join(dir, "config.json"), &sk)
	require.NoError(t, err)
	conf := MakeBaseConfig(cc, true, nil, nil)
	conf.Launcher.Apps = []appserver.AppConfig{{Name: "skychat"}}

	pm := &appserver.MockProcManager{}
	pm.On("ErrorByName", mock.Anything).Return("", false)
	pm.On("ProcByName", mock.Anything).Return((*appserver.Proc)(nil), false)
	l, err := launcher.NewLauncher(logging.New(), launcher.AppLauncherConfig{
		BinPath:   filepath.Join(dir, "bin"),
		LocalPath: filepath.Join(dir, "local"),
		Apps: []appserver.AppConfig{
			{Name: "skychat"},
			{Name: "skymail", LauncherMode: string(appcommon.RunModeInternal)},
		},
	}, nil, nil, pm)
	require.NoError(t, err)

	require.NoError(t, conf.UpdateAppArg(l, "skychat", "--addr", ":8002"))
	_, ok := l.AppState("skymail")
	require.True(t, ok, "a runtime app stays listed")
}

// A policy that is only installed would be lost at the next start, where the app would fall back
// to the visor-wide one.
func TestUpdateAppRoutingPolicySaves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	_, sk := cipher.GenerateKeyPair()
	cc, err := NewCommon(nil, path, &sk)
	require.NoError(t, err)
	conf := MakeBaseConfig(cc, true, nil, nil)
	conf.Launcher.Apps = []appserver.AppConfig{{Name: "proxy-a"}, {Name: "proxy-b"}}

	l, err := launcher.NewLauncher(logging.New(), launcher.AppLauncherConfig{
		BinPath: filepath.Join(t.TempDir(), "bin"), LocalPath: filepath.Join(t.TempDir(), "local"), Apps: conf.Launcher.Apps,
	}, nil, nil, &appserver.MockProcManager{})
	require.NoError(t, err)

	saved := func() []string {
		raw, err := os.ReadFile(path) //nolint:gosec
		require.NoError(t, err)
		var file struct {
			Launcher struct {
				Apps []appserver.AppConfig `json:"apps"`
			} `json:"launcher"`
		}
		require.NoError(t, json.Unmarshal(raw, &file))
		var policies []string
		for _, app := range file.Launcher.Apps {
			policies = append(policies, app.RoutingPolicy)
		}
		return policies
	}
	require.NoError(t, conf.UpdateAppRoutingPolicy(l, "proxy-a", "none"))
	require.Equal(t, []string{"none", ""}, saved())
	require.NoError(t, conf.UpdateAppRoutingPolicy(l, "proxy-b", "preset:adaptive"))
	require.Equal(t, []string{"none", "preset:adaptive"}, saved())
	require.NoError(t, conf.UpdateAppRoutingPolicy(l, "proxy-a", ""))
	require.Equal(t, []string{"", "preset:adaptive"}, saved())
	require.NoError(t, conf.UpdateAppRoutingPolicy(l, "one-time-forward", "none"))
}
