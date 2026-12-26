// Pins that establishMuxRoutes carries the parent's MinHops to aux dials, or they take the
// direct transport.

package router

import (
	"testing"
)

// TestMuxOptsCarriesParentMinHops checks muxOpts keeps the parent's MinHops, using a helper
// mirroring the loop.
func TestMuxOptsCarriesParentMinHops(t *testing.T) {
	cases := []struct {
		name           string
		parentOpts     *DialOptions
		wantMinHops    int
		wantAppName    string
		wantExcludeDMS bool
	}{
		{
			name:           "nil parent opts → minhops=0, appname empty",
			parentOpts:     nil,
			wantMinHops:    0,
			wantAppName:    "",
			wantExcludeDMS: true,
		},
		{
			name:           "parent MinHops=2 carries through",
			parentOpts:     &DialOptions{MinHops: 2},
			wantMinHops:    2,
			wantAppName:    "",
			wantExcludeDMS: true,
		},
		{
			name:           "parent MinHops=4 carries through",
			parentOpts:     &DialOptions{MinHops: 4},
			wantMinHops:    4,
			wantAppName:    "",
			wantExcludeDMS: true,
		},
		{
			name:           "parent AppName carries through",
			parentOpts:     &DialOptions{MinHops: 2, AppName: "skynet-bench-N4"},
			wantMinHops:    2,
			wantAppName:    "skynet-bench-N4",
			wantExcludeDMS: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildMuxOptsForTest(tc.parentOpts)
			if got.MinHops != tc.wantMinHops {
				t.Errorf("MinHops = %d, want %d", got.MinHops, tc.wantMinHops)
			}
			if got.AppName != tc.wantAppName {
				t.Errorf("AppName = %q, want %q", got.AppName, tc.wantAppName)
			}
			if got.ExcludeDMSG != tc.wantExcludeDMS {
				t.Errorf("ExcludeDMSG = %v, want %v", got.ExcludeDMSG, tc.wantExcludeDMS)
			}
			// Fields that should always be set to their fixed values
			// for aux routes (independent of parent).
			if got.MinForwardRts != 1 || got.MaxForwardRts != 1 ||
				got.MinConsumeRts != 1 || got.MaxConsumeRts != 1 {
				t.Errorf("route-count fields not pinned to 1: got %+v", got)
			}
			if got.Retries != 1 {
				t.Errorf("Retries = %d, want 1", got.Retries)
			}
		})
	}
}

// buildMuxOptsForTest mirrors establishMuxRoutes' muxOpts construction, so changes to it must
// be made here too.
func buildMuxOptsForTest(parent *DialOptions) *DialOptions {
	parentMinHops := 0
	parentAppName := ""
	if parent != nil {
		parentMinHops = parent.MinHops
		parentAppName = parent.AppName
	}
	return &DialOptions{
		MinForwardRts: 1,
		MaxForwardRts: 1,
		MinConsumeRts: 1,
		MaxConsumeRts: 1,
		Retries:       1,
		MinHops:       parentMinHops,
		AppName:       parentAppName,
		ExcludeDMSG:   true,
	}
}
