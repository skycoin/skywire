//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/gui_test.go c3-vis-core
package visor

import (
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestReadEmbeddedIcon(t *testing.T) {
	b, err := readSysTrayIcon()
	require.NoError(t, err)
	require.NotEqual(t, 0, len(b))
}

func TestTrayHypervisorAddr(t *testing.T) {
	conf := &visorconfig.V1{}
	require.Empty(t, getHVAddr(conf))
	require.Empty(t, getVPNAddr(conf))

	conf.Hypervisor = &visorconfig.HypervisorConfig{}
	for listen, want := range map[string]string{
		"":                               "",
		skyenv.DefaultHypervisorHTTPAddr: "http://127.0.0.1:8000",
		":8000":                          "http://127.0.0.1:8000",
		"0.0.0.0:8080":                   "http://127.0.0.1:8080",
		"[::]:8000":                      "http://127.0.0.1:8000",
		"192.168.1.5:8000":               "http://192.168.1.5:8000",
	} {
		conf.Hypervisor.HTTPAddr = listen
		require.Equal(t, want, getHVAddr(conf), listen)
	}
	require.Equal(t, "https://192.168.1.5:8000", getHVAddr(&visorconfig.V1{Hypervisor: &visorconfig.HypervisorConfig{HTTPAddr: "192.168.1.5:8000", EnableTLS: true}}))

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	conf.Hypervisor.HTTPAddr = l.Addr().String()
	require.True(t, isHypervisorRunning(getHVAddr(conf)))
	require.NoError(t, l.Close())
	require.False(t, isHypervisorRunning(getHVAddr(conf)))
}

// Every text of the tray menu is in each translation.
func TestTrayTexts(t *testing.T) {
	src, err := os.ReadFile("gui.go")
	require.NoError(t, err)
	keys := regexp.MustCompile(`trayText\("([a-z-]+)"\)`).FindAllSubmatch(src, -1)
	require.NotEmpty(t, keys)
	for _, lang := range ui2.Langs {
		b, err := fs.ReadFile(ui2.Translations(), lang.Code+".json")
		require.NoError(t, err)
		var texts struct{ Tray map[string]string }
		require.NoError(t, json.Unmarshal(b, &texts))
		for _, key := range keys {
			require.NotEmpty(t, texts.Tray[string(key[1])], "%s: %s", lang.Code, key[1])
		}
	}
}

func TestTraySystemLangs(t *testing.T) {
	if runtime.GOOS == "windows" {
		require.NotEmpty(t, systemLangs())
		return
	}
	for env, want := range map[string]string{"zh_CN.UTF-8": "zh", "pt_BR": "pt", "C.UTF-8": "en", "": "en"} {
		t.Setenv("LC_ALL", env)
		t.Setenv("LC_MESSAGES", "")
		t.Setenv("LANG", "")
		require.Equal(t, want, ui2.PickLang("", systemLangs()), env)
	}
}

type noNetwork struct{}

func (noNetwork) RoundTrip(*http.Request) (*http.Response, error) { return nil, net.ErrClosed }

// TestTrayOnlyConfig runs what the tray does with its config before it shows the menu.
func TestTrayOnlyConfig(t *testing.T) {
	conf, err := trayConfig("127.0.0.1:1")
	require.NoError(t, err)
	log := logging.NewMasterLogger()
	require.NotNil(t, getSystrayHTTPClient(t.Context(), conf, log))
	require.Empty(t, getAvailPublicServers(conf, servicedisc.ServiceTypeVPN, &http.Client{Transport: noNetwork{}}, log.PackageLogger("t")))
	require.Equal(t, "http://127.0.0.1:8000", getHVAddr(conf))
	require.False(t, isVPNExists(conf))
	stopVisor()
}
