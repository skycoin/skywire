//go:build (cgo && unix) || js

package gioterm

import (
	"image"

	"github.com/0magnet/gio/io/event"
	"github.com/0magnet/gio/layout"
	"github.com/0magnet/gio/op"
	"github.com/0magnet/gio/op/clip"
)

// SurfaceLayer is drawn with Gio over a TabSurface's frames, when the
// program gives it to the surface's LayerSet. The constraints are the tab's
// area exactly. Its pointer handlers sit over the surface's, which still
// gets the pointer wherever the layer takes none. keys is the terminal's key
// target, for a layer that took the key focus to hand it back.
type SurfaceLayer func(gtx layout.Context, keys event.Tag)

// layerPaint draws the active tab's surface layer, if it has one, over the
// tab's area at top.
func layerPaint(gtx layout.Context, layer any, keys event.Tag, top image.Point, area image.Point) {
	l, ok := layer.(SurfaceLayer)
	if !ok || l == nil {
		return
	}
	shift := op.Offset(top).Push(gtx.Ops)
	cl := clip.Rect{Max: area}.Push(gtx.Ops)
	lgtx := gtx
	lgtx.Constraints = layout.Exact(area)
	l(lgtx, keys)
	cl.Pop()
	shift.Pop()
}
