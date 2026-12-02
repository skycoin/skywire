// Package visor pkg/visor/hypervisor_handlers_ui2_rewardslist.go c3-vis-core
package visor

import (
	"net/http"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// The visor list's rewards view: each visor's last seven days of rewards
// from the reward system, fetched in parallel as the Angular view does.
// The visors of a sub-hypervisor are listed under its row, as in the
// visor list.

func (hv *Hypervisor) ui2RewardsListRoutes(r *httputil.Router) {
	r.Get("/rewards", hv.ui2RewardsList())
}

func (hv *Hypervisor) ui2RewardsList() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second)) //nolint:errcheck
		l := ui2.RewardsList{Dates: ui2.LastDays(time.Now(), 7)}
		for _, n := range ui2.TreeOrder(ui2NodesOf(hv.visorTree())) {
			l.Rows = append(l.Rows, ui2.RewardRow{Node: n})
		}
		keep := map[string]bool{}
		for _, d := range l.Dates {
			keep[d] = true
		}
		// A visor listed twice, directly and under a sub-hypervisor, is
		// asked for once.
		fetched := map[string]*ui2.RewardRow{}
		var wg sync.WaitGroup
		for i := range l.Rows {
			if fetched[l.Rows[i].PK] != nil {
				continue
			}
			row := &l.Rows[i]
			row.Daily = map[string]ui2.RewardDay{}
			fetched[row.PK] = row
			wg.Add(1)
			go func() {
				defer wg.Done()
				body, _, err := hv.rewardSystemGet("skycoin-rewards/visor/" + row.PK + "?days=7")
				var days []ui2.RewardDay
				if err == nil {
					days, _, err = ui2.ParseRewardHistory(body)
				}
				if err != nil {
					row.Err = err.Error()
					return
				}
				for _, d := range days {
					if keep[d.Date] {
						row.Daily[d.Date] = d
						row.Total += d.Amount
					}
				}
			}()
		}
		wg.Wait()
		for i := range l.Rows {
			src := fetched[l.Rows[i].PK]
			l.Rows[i].Daily, l.Rows[i].Total, l.Rows[i].Err = src.Daily, src.Total, src.Err
		}
		hv.render(w, r, ui2.RewardsListPage(l))
	}
}
