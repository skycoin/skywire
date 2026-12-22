package visor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestForwardPeers(t *testing.T) {
	var f forwardPeers
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	require.Empty(t, f.list(80))

	first, second := f.opened(80, a), f.opened(80, a)
	f.opened(80, b)()
	got := f.list(80)
	require.Len(t, got, 2)
	require.Equal(t, a, got[0].PK, "the connected key comes first")
	require.Equal(t, 2, got[0].Conns)
	require.Zero(t, got[1].Conns)
	require.False(t, got[1].LastSeen.IsZero())

	first()
	first()
	require.Equal(t, 1, f.list(80)[0].Conns, "ending twice counts once")
	for range forwardPeersMax + 10 {
		pk, _ := cipher.GenerateKeyPair()
		f.opened(80, pk)()
	}
	got = f.list(80)
	require.Len(t, got, forwardPeersMax)
	require.Equal(t, a, got[0].PK, "a connected key is never dropped")

	f.forget(80)
	require.Empty(t, f.list(80))
	second()
}

// Who used a port is runtime state: the UI sends the listed entry back on an
// edit, and it must not reach the saved file.
func TestForwardPeersNotStored(t *testing.T) {
	v := forwardTestVisor(t)
	pk, _ := cipher.GenerateKeyPair()
	require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{Port: 18082, Skynet: true}))
	defer v.forwardPeers.opened(18082, pk)()

	ports, err := v.ListForwardedPorts()
	require.NoError(t, err)
	require.Len(t, ports[0].Peers, 1)
	require.NoError(t, v.UpdateForwardedPort(ports[0]))
	require.Empty(t, v.forwardedPorts.Get(18082).Peers)
}
