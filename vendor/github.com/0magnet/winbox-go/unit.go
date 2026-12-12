//go:build js && wasm

package winbox

import "github.com/0magnet/winbox-go/wm"

// Unit is a position or dimension value: pixels, a percentage of the
// available space, or a keyword (Center, Right, Bottom). The zero value
// means "not set" and picks the same default the original library would.
type Unit = wm.Unit

// Px returns a Unit of v pixels.
func Px(v float64) Unit { return wm.Px(v) }

// Pct returns a Unit of v percent of the available space.
func Pct(v float64) Unit { return wm.Pct(v) }

var (
	// Center centers the window on the given axis.
	Center = wm.Center
	// Right aligns the window to the right edge (x axis).
	Right = wm.Right
	// Bottom aligns the window to the bottom edge (y axis).
	Bottom = wm.Bottom
)
