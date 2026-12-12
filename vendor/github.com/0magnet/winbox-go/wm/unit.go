package wm

import "math"

type unitKind uint8

const (
	unitUnset unitKind = iota
	unitPx
	unitPct
	unitCenter
	unitEdge
)

// Unit is a position or dimension value: pixels, a percentage of the
// available space, or a keyword (Center, Right, Bottom). The zero value
// means "not set" and picks the same default the original library would.
type Unit struct {
	kind unitKind
	v    float64
}

// Px returns a Unit of v pixels.
func Px(v float64) Unit { return Unit{unitPx, v} }

// Pct returns a Unit of v percent of the available space.
func Pct(v float64) Unit { return Unit{unitPct, v} }

var (
	// Center centers the window on the given axis.
	Center = Unit{kind: unitCenter, v: 0}
	// Right aligns the window to the right edge (x axis).
	Right = Unit{kind: unitEdge, v: 0}
	// Bottom aligns the window to the bottom edge (y axis).
	Bottom = Unit{kind: unitEdge, v: 0}
)

// Given reports whether the unit carries a value. It mirrors the JS
// truthiness check on option values: an unset unit and 0px are not given.
func (u Unit) Given() bool {
	return !(u.kind == unitUnset || (u.kind == unitPx && u.v == 0))
}

// Unset reports whether the unit is the zero value.
func (u Unit) Unset() bool { return u.kind == unitUnset }

// Resolve turns the unit into pixels. base is the available space on the
// axis and extent the size of the thing being placed, which Center and the
// edge keywords subtract.
func (u Unit) Resolve(base, extent float64) float64 {
	switch u.kind {
	case unitCenter:
		return math.Trunc((base-extent)/2 + 0.5)
	case unitEdge:
		return base - extent
	case unitPct:
		return math.Trunc(base/100*u.v + 0.5)
	default:
		return u.v
	}
}
