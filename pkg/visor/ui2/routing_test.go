package ui2

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// TestGroupsOfForward names a skynet forward's group by the app it was
// dialed with and counts its legs and traffic.
func TestGroupsOfForward(t *testing.T) {
	localPK, _ := cipher.GenerateKeyPair()
	remotePK, _ := cipher.GenerateKeyPair()
	routes := []visorapi.AppRouteStatus{
		{AppName: "port:49154", Route: router.RouteStatus{
			LocalPK: localPK, RemotePK: remotePK, LocalPort: 49154, RemotePort: 59,
			Initiator: true, BandwidthSent: 2048, BandwidthReceived: 1 << 20, DownloadSpeed: 4096,
			Transports: []router.RouteTransport{{ID: uuid.New(), FwdRuleID: 7, RvsRuleID: 8}, {ID: uuid.New()}},
		}},
		{AppName: "skysocks-client", Route: router.RouteStatus{LocalPK: localPK, RemotePK: remotePK, LocalPort: 3, RemotePort: 3}},
	}
	tags := GroupAppTags([]visorapi.MuxRouteGroupInfo{{
		AppName: "skynet-client-8080",
		Desc:    routing.RouteDescriptorFields{SrcPK: remotePK, SrcPort: 59, DstPK: localPK, DstPort: 49154},
	}})

	gs := GroupsOf(routes, tags)
	require.Len(t, gs, 2)
	g := gs[0]
	require.Equal(t, "skynet-client-8080", g.App)
	require.Equal(t, remotePK.Hex(), g.Remote)
	require.Equal(t, "59:49154", g.Ports)
	require.Equal(t, 2, g.Legs)
	require.Equal(t, "7", g.FwdRID)
	require.Equal(t, "1.0 MiB", Bytes(g.Received))
	require.Equal(t, "4.0 KiB/s", Speed(g.DownSpeed))
	require.Equal(t, "-", Speed(g.UpSpeed))
	require.Equal(t, "skysocks-client", gs[1].App)
	require.Equal(t, 0, gs[1].Legs)
	require.Empty(t, gs[1].FwdRID)
}
