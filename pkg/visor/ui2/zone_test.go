// Package ui2 pkg/visor/ui2/zone_test.go c3-vis-core
package ui2

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestZoneOf(t *testing.T) {
	at := time.Date(2026, 12, 29, 15, 37, 50, 0, time.UTC)
	for cookie, want := range map[string]string{
		"Asia/Shanghai:480":    "2026-12-29 23:37:50",
		"No/Such_Zone:-300":    "2026-12-29 10:37:50",
		":330":                 "2026-12-29 21:07:50",
		"":                     at.Local().Format(time.DateTime),
		"../../etc/passwd:x":   at.Local().Format(time.DateTime),
		"No/Such_Zone:9999999": at.Local().Format(time.DateTime),
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Cookie", ZoneCookie+"="+cookie)
		ctx := With(context.Background(), Page{Zone: ZoneOf(r)}, nil)
		require.Equal(t, want, InZone(ctx, at).Format(time.DateTime), cookie)
	}
	require.Equal(t, time.Local, ZoneOf(httptest.NewRequest(http.MethodGet, "/", nil)))
}
