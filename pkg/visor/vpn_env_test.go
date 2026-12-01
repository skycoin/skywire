// Package visor pkg/visor/vpn_env_test.go c3-vis-core
package visor

import (
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/vpn"
)

type fakeCarrierSession struct {
	carrier string
	dialed  string
	remote  net.Addr
}

func (s fakeCarrierSession) Carrier() string         { return s.carrier }
func (s fakeCarrierSession) CarrierAddr() string     { return s.dialed }
func (s fakeCarrierSession) RemoteTCPAddr() net.Addr { return s.remote }

// The vpn-client is handed every dmsg server it must keep reachable outside
// the tunnel, and resolves each one. A skynet-carried session's remote is the
// server's key and port, which resolves to nothing — the phone's vpn-client
// refused to start on it with "lookup <pk>: no such host".
func TestVPNDirectDmsgAddr(t *testing.T) {
	t.Run("a directly dialed server is routed around the tunnel", func(t *testing.T) {
		addr, ok := vpnDirectDmsgAddr(fakeCarrierSession{
			carrier: dmsg.CarrierTCP,
			remote:  &net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 8080},
		})
		require.True(t, ok)
		require.Equal(t, "203.0.113.7:8080", addr)
	})

	t.Run("a skynet-carried server has no address to route", func(t *testing.T) {
		pk, _ := cipher.GenerateKeyPair()
		remote := appnet.Addr{Net: appnet.TypeSkynet, PubKey: pk, Port: routing.Port(70)}
		addr, ok := vpnDirectDmsgAddr(fakeCarrierSession{carrier: dmsg.CarrierSkynet, remote: remote})
		require.False(t, ok, "would have handed the vpn-client %q to resolve", remote.String())
		require.Empty(t, addr)
	})

	t.Run("a browser WebSocket gives the host it dialed", func(t *testing.T) {
		addr, ok := vpnDirectDmsgAddr(fakeCarrierSession{
			carrier: dmsg.CarrierWS,
			dialed:  "wss://dmsg1.skywire.dev/dmsg",
			remote:  wsAddr{},
		})
		require.True(t, ok)
		require.Equal(t, "dmsg1.skywire.dev:443", addr)
	})
}

// wsAddr is the address a browser WebSocket reports.
type wsAddr struct{}

func (wsAddr) Network() string { return "websocket" }
func (wsAddr) String() string  { return "websocket/unknown-addr" }

// A dmsg:// resolver names no IP, so without its UDP address the vpn-client
// routed the visor's sudph session to the resolver through the tunnel.
func TestVPNEnvMakerRoutesTheResolverUDPAddress(t *testing.T) {
	env := func(ar string, udp func() string) map[string]string {
		conf := &visorconfig.V1{Transport: &visorconfig.Transport{AddressResolver: ar}}
		envs, err := vpnEnvMaker(conf, nil, nil, nil, udp)()
		require.NoError(t, err)
		out := map[string]string{}
		for _, kv := range envs {
			k, v, _ := strings.Cut(kv, "=")
			out[k] = v
		}
		return out
	}
	udp := func() string { return "203.0.113.5:30178" }

	require.Equal(t, "203.0.113.5:30178", env("dmsg://03234b2ee4128d1f78c180d06911102906c80795dfe41bd6253f2619c8b6252a02:80", udp)[vpn.AddressResolverAddrEnvKey])
	require.Equal(t, "203.0.113.5:30178", env("", udp)[vpn.AddressResolverAddrEnvKey])
	require.Equal(t, "http://198.51.100.9:9093", env("http://198.51.100.9:9093", udp)[vpn.AddressResolverAddrEnvKey],
		"a resolver configured by IP keeps that address")
	require.Empty(t, env("", nil)[vpn.AddressResolverAddrEnvKey])
}
