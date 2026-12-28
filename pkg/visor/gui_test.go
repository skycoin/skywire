//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/gui_test.go c3-vis-core
package visor

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skyenv"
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
