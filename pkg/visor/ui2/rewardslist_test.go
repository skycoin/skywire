package ui2

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRewardsListRender(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	dates := LastDays(now, 7)
	require.Equal(t, "2026-11-11", dates[0])
	require.Equal(t, "2026-11-05", dates[6])
	l := RewardsList{Dates: dates, Rows: []RewardRow{{
		Node:  Node{PK: "02ab", Online: true, Reward: "addr1"},
		Daily: map[string]RewardDay{"2026-11-10": {Amount: 1.5, Sent: true}},
		Total: 1.5,
	}}}
	out := renderEN(t, RewardsListPage(l))
	require.Contains(t, out, "Nov 10")
	require.Contains(t, out, `<span class="ok" title="">1.500</span>`)
	require.Contains(t, out, "addr1")
}

func TestRewardsListNestsSubHypervisorVisors(t *testing.T) {
	tree := []Node{{PK: "hv", Online: true}, {PK: "sub", Online: true, Children: []Node{{PK: "far", Online: true, ViaSub: true}}}}
	var l RewardsList
	for _, n := range TreeOrder(tree) {
		l.Rows = append(l.Rows, RewardRow{Node: n})
	}
	require.Len(t, l.Rows, 3)
	require.Equal(t, "sub", l.Rows[2].Parent)
	out := renderEN(t, RewardsListPage(l))
	require.Contains(t, out, `class="child open" data-pk="far"`, "the second level is listed, under its sub-hypervisor")
	require.NotContains(t, out, `visors/far/rewards`, "a visor only a sub-hypervisor manages does not open here, as in the visor list")
	require.Contains(t, out, `href="visors/sub/rewards"`)
}
