// Package visor pkg/visor/visor_browser_test.go c3-vis-core
package visor

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// The page of the visor starts to listen seconds after the visor itself.
func TestHypervisorUIWait(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := lis.Addr().String()
	require.NoError(t, lis.Close())
	require.False(t, hypervisorUIWait("http://"+addr, 100*time.Millisecond))

	go func() {
		time.Sleep(700 * time.Millisecond)
		if lis, err := net.Listen("tcp", addr); err == nil {
			time.Sleep(5 * time.Second)
			_ = lis.Close() //nolint:errcheck,gosec
		}
	}()
	require.True(t, hypervisorUIWait("https://"+addr, 5*time.Second))
	require.False(t, hypervisorUIWait("", time.Second))
}

func TestHVAddr(t *testing.T) {
	conf := &visorconfig.V1{}
	require.Empty(t, getHVAddr(conf))
	conf.Hypervisor = &visorconfig.HypervisorConfig{HTTPAddr: ":8000"}
	require.Equal(t, "http://127.0.0.1:8000", getHVAddr(conf))
	conf.Hypervisor.HTTPAddr, conf.Hypervisor.EnableTLS = "0.0.0.0:8443", true
	require.Equal(t, "https://127.0.0.1:8443", getHVAddr(conf))
}
