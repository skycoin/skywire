package ui2

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func vpnTestPK(c byte) string { return "02" + strings.Repeat(string(c), 64) }

// TestVPNSavedImport reads the Angular UI's VpnServers value and merges it
// without overwriting what the hypervisor already holds.
func TestVPNSavedImport(t *testing.T) {
	fav, blk, hist := vpnTestPK('a'), vpnTestPK('b'), vpnTestPK('c')
	angular := `{"version":7,"selectedServerPk":"` + fav + `","serverList":[
		{"countryCode":"de","name":"` + fav + `","customName":"Home","pk":"` + fav + `","lastUsed":0,"inHistory":false,"flag":"Favorite","location":"","note":"","personalNote":null,"enteredManually":true},
		{"countryCode":"us","name":"","customName":null,"pk":"` + blk + `","lastUsed":0,"inHistory":false,"flag":"Blocked","location":"","note":"","personalNote":"slow","enteredManually":false},
		{"countryCode":"fr","name":"","customName":null,"pk":"` + hist + `","lastUsed":1700000000000,"inHistory":true,"flag":"None","location":"","note":"","personalNote":null,"enteredManually":false}]}`

	var s VPNSaved
	s.NameSet(blk, "Mine")
	changed, err := s.Import(angular, "false", VPNUnitsBytes)
	require.NoError(t, err)
	require.True(t, changed)

	f, ok := s.Find(fav)
	require.True(t, ok)
	require.Equal(t, VPNFlagFavorite, f.Flag)
	require.Equal(t, "Home", f.CustomName)
	b, _ := s.Find(blk)
	require.Equal(t, "Mine", b.CustomName, "a name set on the hypervisor stays")
	require.Equal(t, VPNFlagBlocked, b.Flag)
	require.Equal(t, "slow", b.PersonalNote)
	h, _ := s.Find(hist)
	require.True(t, h.InHistory)
	require.False(t, s.IPLookup())
	require.Equal(t, VPNUnitsBytes, s.Units())

	changed, err = s.Import(angular, "true", VPNUnitsBits)
	require.NoError(t, err)
	require.False(t, changed, "a second import of the same data changes nothing")
	require.False(t, s.IPLookup(), "settings already held are kept")

	_, err = s.Import("{", "", "")
	require.Error(t, err)
}

// TestVPNSavedLists covers the flag, history and clean up rules of
// vpn-saved-data.service.ts.
func TestVPNSavedLists(t *testing.T) {
	var s VPNSaved
	pk := vpnTestPK('d')
	s.FlagSet(pk, VPNFlagFavorite)
	s.FlagSet(pk, VPNFlagBlocked)
	x, _ := s.Find(pk)
	require.Equal(t, VPNFlagBlocked, x.Flag, "blocking moves a favorite out of favorites")
	s.FlagSet(pk, VPNFlagNone)
	_, ok := s.Find(pk)
	require.False(t, ok, "a server with nothing saved is dropped")

	for i := range vpnHistoryMax + 2 {
		s.HistoryAdd(fmt.Sprintf("02%064x", i), "", int64(i))
	}
	n := 0
	for _, x := range s.Servers {
		if x.InHistory {
			n++
		}
	}
	require.Equal(t, vpnHistoryMax, n)
	require.Len(t, s.Servers, vpnHistoryMax, "servers that fell out of the history are dropped")

	s.ManualAdd(pk, " Name ", "")
	x, _ = s.Find(pk)
	require.Equal(t, "Name", x.CustomName)
	require.True(t, x.EnteredManually)
}

func TestVPNArgValue(t *testing.T) {
	args := []string{"--srv=" + vpnTestPK('a'), "-dns", "1.1.1.1", "--killswitch"}
	v, ok := VPNArgValue(args, "srv")
	require.True(t, ok)
	require.Equal(t, vpnTestPK('a'), v)
	v, _ = VPNArgValue(args, "dns")
	require.Equal(t, "1.1.1.1", v)
	v, ok = VPNArgValue(args, "killswitch")
	require.True(t, ok)
	require.Empty(t, v)
	_, ok = VPNArgValue(args, "pk")
	require.False(t, ok)

	// A repeated flag shows the server the client runs with: the last one.
	v, _ = VPNArgValue(append(args, "--srv", vpnTestPK('b')), "srv")
	require.Equal(t, vpnTestPK('b'), v)
}

// TestVPNClientOf reads the state, server and settings as processAppData.
func TestVPNClientOf(t *testing.T) {
	srv := vpnTestPK('f')
	sum := &visorapi.Summary{MinHops: 2, Overview: &visorapi.Overview{PublicIP: "203.0.113.5", CountryCode: "DE", Apps: []*appserver.AppState{{
		AppConfig:      appserver.AppConfig{Name: VPNClientApp, Args: []string{"--srv", srv, "--killswitch=true", "--dns=9.9.9.9"}},
		Status:         appserver.AppStatusRunning,
		DetailedStatus: appserver.AppDetailedStatusRunning,
	}}}}
	var saved VPNSaved
	saved.NameSet(srv, "Exit")
	v := VPNClientOf("pk", sum, saved)
	require.True(t, v.Installed)
	require.True(t, v.Connected())
	require.Equal(t, "Exit", v.ServerLabel())
	require.True(t, v.Killswitch)
	require.Equal(t, "9.9.9.9", v.DNS)
	require.Equal(t, 2, v.MinHops)

	sum.Overview.Apps[0].Status, sum.Overview.Apps[0].DetailedStatus = appserver.AppStatusErrored, "boom"
	v = VPNClientOf("pk", sum, saved)
	require.False(t, v.Running)
	require.Equal(t, "boom", v.LastError)

	c := VPNConnOf([]appserver.ConnectionSummary{
		{Latency: 100 * time.Millisecond, UploadSpeed: 100, BandwidthSent: 5, ConnectionDuration: 3},
		{Latency: 300 * time.Millisecond, UploadSpeed: 300, BandwidthSent: 7, ConnectionDuration: 9},
	})
	require.InDelta(t, 200, c.LatencyMS, 0.01)
	require.InDelta(t, 200, c.UpBps, 0.01)
	require.Equal(t, uint64(12), c.Sent)
	require.Equal(t, int64(9), c.DurationS)
	require.Equal(t, "1.6 kbit/s", v.SpeedText(200))
}

// TestVPNServerListOf leaves blocked servers out of the public list.
func TestVPNServerListOf(t *testing.T) {
	a, b := vpnTestPK('1'), vpnTestPK('2')
	var saved VPNSaved
	saved.FlagSet(b, VPNFlagBlocked)
	public := []ServerRow{{PK: a, Country: "DE"}, {PK: b, Country: "US"}}
	l := VPNServerListOf("pk", "public", public, saved, a, ListQuery{})
	require.Len(t, l.Rows, 1)
	require.True(t, l.Rows[0].Current)
	l = VPNServerListOf("pk", "blocked", public, saved, a, ListQuery{})
	require.Len(t, l.Rows, 1)
	require.Equal(t, b, l.Rows[0].PK)
	l = VPNServerListOf("pk", "favorites", public, saved, a, ListQuery{})
	require.Empty(t, l.Rows)
	require.Equal(t, "vpn.server-list.empty-favorites", l.emptyKey())
}
