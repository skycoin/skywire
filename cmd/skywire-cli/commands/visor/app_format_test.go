// Package clivisor tests of the formatAppList status-to-string mapping, so a Starting app
// does not show as "stopped".

package clivisor

import (
	"strings"
	"testing"

	"github.com/skycoin/skywire/pkg/app/appserver"
)

func TestFormatAppList_RendersEveryAppStatus(t *testing.T) {
	cases := []struct {
		status     appserver.AppStatus
		wantStatus string
	}{
		{appserver.AppStatusStopped, "stopped"},
		{appserver.AppStatusRunning, "running"},
		{appserver.AppStatusErrored, "errored"},
		{appserver.AppStatusStarting, "starting"},
	}

	for _, tc := range cases {
		t.Run(tc.wantStatus, func(t *testing.T) {
			states := []*appserver.AppState{
				{
					Name:           "test-app",
					Port:           42,
					Status:         tc.status,
					DetailedStatus: "any-detail",
				},
			}

			rows, text := formatAppList(states)
			if len(rows) != 1 {
				t.Fatalf("expected 1 row, got %d", len(rows))
			}
			if rows[0].Status != tc.wantStatus {
				t.Errorf("Status=%q, want %q", rows[0].Status, tc.wantStatus)
			}
			if !strings.Contains(text, tc.wantStatus) {
				t.Errorf("text output missing %q; got:\n%s", tc.wantStatus, text)
			}
		})
	}
}

func TestFormatAppList_UnknownStatusFallsBackToStopped(t *testing.T) {
	// An unknown AppStatus should fall back to "stopped" rather than panic.
	states := []*appserver.AppState{
		{
			Name: "test", Port: 1,
			Status: appserver.AppStatus(99), // bogus
		},
	}
	rows, _ := formatAppList(states)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if rows[0].Status != "stopped" {
		t.Errorf("unknown status: rendered %q, want fallback %q", rows[0].Status, "stopped")
	}
}
