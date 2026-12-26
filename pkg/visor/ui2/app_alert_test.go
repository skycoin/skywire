package ui2

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestStoppedAppAlertWaitsForTheStart(t *testing.T) {
	alerted := func(uptime float64, why string) bool {
		app := &appserver.AppState{DetailedStatus: why, Status: appserver.AppStatusStopped}
		app.Name, app.AutoStart = "skychat", true
		i := Info{Sum: visorapi.Summary{Uptime: uptime, Overview: &visorapi.Overview{Apps: []*appserver.AppState{app}}}}
		ctx := context.Background()
		for _, a := range i.Alerts(ctx) {
			if a.Text == T(ctx, "node.overview.alert-app-stopped", "app", "skychat") ||
				a.Text == T(ctx, "node.overview.alert-app-stopped-why", "app", "skychat", "why", why) {
				return true
			}
		}
		return false
	}
	require.False(t, alerted(20, ""), "the visor has just started")
	require.True(t, alerted(appStartGrace, ""))
	require.True(t, alerted(20, "port is taken"), "a given reason is shown at once")
}
