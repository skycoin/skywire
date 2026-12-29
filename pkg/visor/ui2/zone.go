// Package ui2 pkg/visor/ui2/zone.go c3-vis-core
package ui2

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ZoneCookie holds the time zone of the browser as <name>:<minutes east of UTC>.
// ui2.js keeps it current.
const ZoneCookie = "ui2-zone"

// zoneMinutesMax is the largest offset in use, UTC+14.
const zoneMinutesMax = 14 * 60

// ZoneOf is the time zone of the browser that sent r, else that of this computer.
func ZoneOf(r *http.Request) *time.Location {
	c, err := r.Cookie(ZoneCookie)
	if err != nil {
		return time.Local
	}
	name, offset, _ := strings.Cut(c.Value, ":")
	if name != "" && name != "Local" {
		if zone, err := time.LoadLocation(name); err == nil {
			return zone
		}
	}
	// Windows has no zone files, so there the current offset has to do.
	minutes, err := strconv.Atoi(offset)
	if err != nil || minutes < -zoneMinutesMax || minutes > zoneMinutesMax {
		return time.Local
	}
	return time.FixedZone("", minutes*60)
}

// InZone is t in the time zone of the page.
func InZone(ctx context.Context, t time.Time) time.Time {
	if zone := From(ctx).Zone; zone != nil {
		return t.In(zone)
	}
	return t.Local()
}

// zoneMinutes is the offset the page renders with now. ui2.js compares it with its own.
func zoneMinutes(ctx context.Context) string {
	_, seconds := InZone(ctx, time.Now()).Zone()
	return strconv.Itoa(seconds / 60)
}
