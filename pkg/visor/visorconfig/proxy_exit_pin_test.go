package visorconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
)

// A browser visor's stored --srv is dropped once and the drop is persisted, so
// a pin set later survives the next boot.
func TestProxyExitPinDropOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	_, sk := cipher.GenerateKeyPair()
	cc, err := NewCommon(nil, path, &sk)
	require.NoError(t, err)
	conf := MakeBaseConfig(cc, true, nil, nil)
	conf.Launcher.Apps = []appserver.AppConfig{
		{Name: "skychat", Args: []string{"--srv", "keep"}},
		{Name: "skysocks-client", Args: []string{"--addr", ":1080", "--reconnect", "--srv", "stale"}},
	}

	dropped, err := conf.ProxyExitPinDropOnce("skysocks-client")
	require.NoError(t, err)
	require.Equal(t, "stale", dropped)
	require.Equal(t, []string{"--addr", ":1080", "--reconnect"}, conf.Launcher.Apps[1].Args)
	require.Equal(t, []string{"--srv", "keep"}, conf.Launcher.Apps[0].Args, "other apps are untouched")

	raw, err := os.ReadFile(path) //nolint:gosec // test temp dir
	require.NoError(t, err)
	var onDisk struct {
		Launcher struct {
			Dropped bool `json:"proxy_exit_pins_dropped"`
		} `json:"launcher"`
	}
	require.NoError(t, json.Unmarshal(raw, &onDisk))
	require.True(t, onDisk.Launcher.Dropped, "the drop is persisted")

	conf.Launcher.Apps[1].Args = append(conf.Launcher.Apps[1].Args, "--srv", "user")
	dropped, err = conf.ProxyExitPinDropOnce("skysocks-client")
	require.NoError(t, err)
	require.Empty(t, dropped, "a pin set after the drop is the user's")
	require.Equal(t, "user", conf.Launcher.Apps[1].Args[len(conf.Launcher.Apps[1].Args)-1])
}
