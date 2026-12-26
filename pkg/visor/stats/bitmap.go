// Package stats pkg/visor/stats/bitmap.go c3-vis-core
// Daily uptime bitmaps of 288 5-minute slots in 36 bytes, bit-identical to TPD's
// redis_uptime.go format.
package stats

import (
	"time"
)

// SlotsPerDay is the number of 5-minute slots in a UTC day.
const SlotsPerDay = 24 * 60 / 5 // 288

// BitmapSize is the byte length of a one-day bitmap.
const BitmapSize = SlotsPerDay / 8 // 36

// SlotForTime returns the 0-based 5-minute slot index for t (in UTC).
func SlotForTime(t time.Time) int {
	utc := t.UTC()
	return (utc.Hour()*60 + utc.Minute()) / 5
}

// SetSlot sets a slot's bit in bm (at least BitmapSize bytes). Out of range slots are
// ignored.
func SetSlot(bm []byte, slot int) {
	if slot < 0 || slot >= SlotsPerDay {
		return
	}
	bm[slot/8] |= 1 << uint(7-slot%8) // MSB-first to match Redis SETBIT
}

// GetSlot reports whether the bit for slot is set in bm.
func GetSlot(bm []byte, slot int) bool {
	if slot < 0 || slot >= SlotsPerDay || len(bm) < BitmapSize {
		return false
	}
	return bm[slot/8]&(1<<uint(7-slot%8)) != 0
}

// Render converts a bitmap to 288 chars, '.' set and ' ' unset, as TPD's v3 timeline. Empty
// input renders as spaces.
func Render(bm []byte) string {
	out := make([]byte, SlotsPerDay)
	for i := range out {
		if GetSlot(bm, i) {
			out[i] = '.'
		} else {
			out[i] = ' '
		}
	}
	return string(out)
}

// And returns the AND of two bitmaps, or nil unless both are BitmapSize bytes.
func And(a, b []byte) []byte {
	if len(a) != BitmapSize || len(b) != BitmapSize {
		return nil
	}
	out := make([]byte, BitmapSize)
	for i := range out {
		out[i] = a[i] & b[i]
	}
	return out
}
