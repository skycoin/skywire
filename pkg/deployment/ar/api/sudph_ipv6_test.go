package api

import (
	"encoding/json"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
)

func TestDialRequestCarriesIPv6(t *testing.T) {
	for stored, want := range map[string]string{
		"2600::1":         "[2600::1]:7773",
		"[2600::1]:40000": "[2600::1]:40000",
		"":                "",
	} {
		a := newTestAPI(t)
		dialer, _ := cipher.GenerateKeyPair()
		dialee, _ := cipher.GenerateKeyPair()
		c1, c2 := net.Pipe()
		a.setUDPConn(dialer, c1)
		got := make(chan []byte, 1)
		go func() {
			buf := make([]byte, 512)
			n, _ := c2.Read(buf) //nolint:errcheck
			got <- buf[:n]
		}()
		require.NoError(t, a.sendDialRequest(dialer, dialee, addrresolver.VisorData{
			RemoteAddr:     "1.2.3.4:5",
			RemoteAddrV6:   stored,
			LocalAddresses: addrresolver.LocalAddresses{Port: "7773"},
		}))
		var rv addrresolver.RemoteVisor
		require.NoError(t, json.Unmarshal(<-got, &rv))
		require.Equal(t, want, rv.AddrV6)
		require.Equal(t, "1.2.3.4:5", rv.Addr)
		c1.Close() //nolint:errcheck,gosec
		c2.Close() //nolint:errcheck,gosec
	}
}

func TestDeclaredIPv6(t *testing.T) {
	require.Equal(t, "2600::1", declaredIPv6(addrresolver.LocalAddresses{PublicIPv6: "2600::1"}))
	require.Empty(t, declaredIPv6(addrresolver.LocalAddresses{PublicIPv6: "fd00::1"}))
	require.Empty(t, declaredIPv6(addrresolver.LocalAddresses{}))
}
