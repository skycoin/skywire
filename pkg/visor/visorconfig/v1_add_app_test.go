//go:build !js

// Package visorconfig pkg/visor/visorconfig/v1_add_app_test.go
package visorconfig

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// AddAppConfig persists the binary as given and the launcher execs it
// as filepath.Join(bin_path, binary), so a name that escapes bin_path
// must be refused at registration (security review of mobile 0.0.16,
// finding 2).
func TestAddAppConfigRejectsBinaryOutsideBinPath(t *testing.T) {
	dir := t.TempDir()
	_, sk := cipher.GenerateKeyPair()
	cc, err := NewCommon(nil, filepath.Join(dir, "config.json"), &sk)
	require.NoError(t, err)
	conf := MakeBaseConfig(cc, true, nil, nil)

	pm := &appserver.MockProcManager{}
	pm.On("ErrorByName", mock.Anything).Return("", false)
	pm.On("ProcByName", mock.Anything).Return((*appserver.Proc)(nil), false)
	l, err := launcher.NewLauncher(logging.New(), launcher.AppLauncherConfig{
		BinPath:   filepath.Join(dir, "bin"),
		LocalPath: filepath.Join(dir, "local"),
	}, nil, nil, pm)
	require.NoError(t, err)

	require.ErrorContains(t, conf.AddAppConfig(l, "rev-test", "../../system/bin/sh"), "invalid app binary name")
	require.ErrorContains(t, conf.AddAppConfig(l, "rev-test", "/system/bin/sh"), "invalid app binary name")
	require.Empty(t, conf.Launcher.Apps, "a refused binary must not be registered")

	require.NoError(t, conf.AddAppConfig(l, "my-app", "my-app.v1.0"))
	require.Len(t, conf.Launcher.Apps, 1)
	require.Equal(t, "my-app.v1.0", conf.Launcher.Apps[0].Binary)
}
