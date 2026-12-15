package ui2

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// TestRouteUsersOfForward sums a skynet forward's legs, traffic and rates
// and draws the route tree status.skywire draws for it.
func TestRouteUsersOfForward(t *testing.T) {
	localPK, _ := cipher.GenerateKeyPair()
	hopPK, _ := cipher.GenerateKeyPair()
	remotePK, _ := cipher.GenerateKeyPair()
	leg := func(alive bool) proxystatus.Leg {
		return proxystatus.Leg{
			RemotePK: remotePK.Hex(), Alive: alive, SentBytes: 1024, RecvBytes: 1 << 19,
			Hops: []proxystatus.Hop{
				{From: localPK.Hex(), To: hopPK.Hex(), TpID: "tp-a", TpType: "stcpr"},
				{From: hopPK.Hex(), To: remotePK.Hex(), TpID: "tp-b", TpType: "dmsg"},
			},
		}
	}
	consumers := []proxystatus.Consumer{
		{Name: "skynet-client-8080", Running: true, Tunnels: []proxystatus.Tunnel{
			{ExitPK: remotePK.Hex(), LocalPort: 49154, RemotePort: 59, Role: proxystatus.RoleActive, Legs: []proxystatus.Leg{leg(true), leg(true)}},
			{Index: 1, ExitPK: remotePK.Hex(), LocalPort: 49155, RemotePort: 59, Role: proxystatus.RoleStandby, Legs: []proxystatus.Leg{leg(false)}},
		}},
		{Name: "inbound :59", Inbound: true},
	}
	speeds := RouteSpeedsOf([]visorapi.AppRouteStatus{{Route: router.RouteStatus{
		RemotePK: remotePK, RemotePort: 59, LocalPort: 49154, UploadSpeed: 2048, DownloadSpeed: 4096,
	}}})

	us := RouteUsersOf(localPK.Hex(), consumers, speeds)
	require.Len(t, us, 2)
	u := us[0]
	require.Equal(t, "running", u.State)
	require.Equal(t, 2, u.Tunnels)
	require.Equal(t, 1, u.Active)
	require.Equal(t, 1, u.Standby)
	require.Equal(t, 2, u.LiveLegs)
	require.Equal(t, "1.5 MiB", Bytes(u.Received))
	require.Equal(t, "4.0 KiB/s", Speed(u.DownSpeed))
	require.Equal(t, []string{remotePK.Hex()}, u.FarEnds)
	require.Contains(t, u.TreeHTML, `<pre class="bitree">`)
	require.Contains(t, u.TreeHTML, localPK.Hex())
	require.Contains(t, u.TreeHTML, hopPK.Hex())
	require.Equal(t, "accepted", us[1].State)
	require.Equal(t, "-", Speed(us[1].UpSpeed))
}
