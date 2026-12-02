package ui2

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestHostUptime(t *testing.T) {
	require.Equal(t, "13d 7h", HostUptime(13*86400+7*3600+59))
	require.Equal(t, "2h 5m", HostUptime(2*3600+5*60))
}

func TestResourceRowsNestSubHypervisorVisors(t *testing.T) {
	rows := []ResRow{
		{Node: Node{PK: "sub", Online: true, Children: []Node{{PK: "far"}}}, TxRate: -1, RxRate: -1},
		{Node: Node{PK: "far", Online: true, ViaSub: true, Parent: "sub"}, Stats: &visorapi.HostStatsInfo{CPUPercent: 12}, TxRate: -1, RxRate: -1},
	}
	out := renderEN(t, ResourceRows(rows, "12:00:00"))
	require.Contains(t, out, `class="row child open" data-pk="far"`)
	require.Contains(t, out, "12.0%")
	require.NotContains(t, out, `visors/far/resources`)
}
