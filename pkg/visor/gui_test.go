//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/gui_test.go c3-vis-core
package visor

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/rpc"
	"os"
	"regexp"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/geo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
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

// TestTrayOnlyConfig runs what the tray does with its config before it shows the menu.
func TestTrayOnlyConfig(t *testing.T) {
	conf, err := trayConfig("127.0.0.1:1")
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:8000", getHVAddr(conf))
	stopVisor()
}

type trayTestVisor struct{ stopped bool }

func (v *trayTestVisor) Suspended(_ *struct{}, out *bool) error {
	*out = v.stopped
	return nil
}

// TestTrayRPCReconnect restarts the visor of a running tray.
func TestTrayRPCReconnect(t *testing.T) {
	serve := func(addr string, visor *trayTestVisor) (net.Listener, chan net.Conn) {
		server := rpc.NewServer()
		require.NoError(t, server.RegisterName(visorapi.RPCPrefix, visor))
		listener, err := net.Listen("tcp", addr)
		require.NoError(t, err)
		conns := make(chan net.Conn, 4)
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				conns <- conn
				go server.ServeConn(conn)
			}
		}()
		return listener, conns
	}
	listener, conns := serve("127.0.0.1:0", &trayTestVisor{})
	addr := listener.Addr().String()
	tray := trayRPCConnect(addr, logging.MustGetLogger("t"))
	suspended, err := tray.suspended()
	require.NoError(t, err)
	require.False(t, suspended)

	require.NoError(t, listener.Close())
	require.NoError(t, (<-conns).Close())
	_, err = tray.suspended()
	require.Error(t, err, "no visor runs")

	listener, _ = serve(addr, &trayTestVisor{stopped: true})
	defer listener.Close() //nolint:errcheck
	suspended, err = tray.suspended()
	require.NoError(t, err)
	require.True(t, suspended, "the new visor answers")
	suspended, err = tray.client().Suspended()
	require.NoError(t, err)
	require.True(t, suspended, "the buttons use the new connection")
}

type trayTestServers struct {
	asked int
	pks   [2]cipher.PubKey
}

func (v *trayTestServers) VPNServers(_ *visorapi.FilterServersIn, out *[]servicedisc.Service) error {
	v.asked++
	switch v.asked {
	case 1:
		return errors.New("not ready")
	case 2:
		return nil
	}
	*out = []servicedisc.Service{
		{Addr: servicedisc.NewSWAddr(v.pks[0], 44), Geo: &geo.LocationData{Country: "DE"}},
		{Addr: servicedisc.NewSWAddr(v.pks[1], 44)},
	}
	return nil
}

// TestTrayServersWait asks a visor that has no list of servers at first.
func TestTrayServersWait(t *testing.T) {
	server := rpc.NewServer()
	var pks [2]cipher.PubKey
	pks[0], _ = cipher.GenerateKeyPair()
	pks[1], _ = cipher.GenerateKeyPair()
	require.NoError(t, server.RegisterName(visorapi.RPCPrefix, &trayTestServers{pks: pks}))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close() //nolint:errcheck
	go server.Accept(listener)

	tray := trayRPCConnect(listener.Addr().String(), logging.MustGetLogger("t"))
	services := trayServersWait(tray, visorapi.API.VPNServers, time.Millisecond)
	require.Len(t, services, 2)
	require.Equal(t, pks[0].String()+" | DE", trayServerTitle(&services[0]))
	require.Equal(t, pks[1].String()+" | NA", trayServerTitle(&services[1]))
}

// The VPN page of a tray that has no config of the visor.
func TestTrayVPNAddr(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	overview := &visorapi.Overview{PubKey: pk, Apps: []*appserver.AppState{{AppConfig: appserver.AppConfig{Name: skyenv.SkysocksClientName}}}}
	require.Empty(t, getVPNAddr("http://127.0.0.1:8000", overview))
	overview.Apps = append(overview.Apps, &appserver.AppState{AppConfig: appserver.AppConfig{Name: skyenv.VPNClientName}})
	require.Equal(t, "http://127.0.0.1:8000/vpn/"+pk.Hex()+"/status", getVPNAddr("http://127.0.0.1:8000", overview))
}
