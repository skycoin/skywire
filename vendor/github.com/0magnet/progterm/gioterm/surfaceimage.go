//go:build (cgo && unix) || js

package gioterm

import (
	"image"

	"github.com/0magnet/gio/gpu/glimage"
	"github.com/0magnet/gio/op"
	"github.com/0magnet/gio/op/clip"
	"github.com/0magnet/gio/op/paint"

	"github.com/0magnet/progterm/glterm"
)

// surfaceImagePaint paints a program's image over its surface
// (TabSurface.ImageSet), within area, the terminal's part of the window,
// which starts at top, and outside the image's covers. A glimage.Drawer is
// drawn on the GPU; other kinds are left out.
func surfaceImagePaint(ops *op.Ops, img glterm.TabSurfaceImage, area image.Point, top int) {
	d, ok := img.Image.(glimage.Drawer)
	at := img.At
	if !ok || at.Intersect(image.Rectangle{Max: area}).Empty() {
		return
	}
	pic := glimage.ImageOp(at.Size(), d)
	shift := image.Pt(0, top)
	for _, r := range rectsLess(at.Intersect(image.Rectangle{Max: area}), img.Covers) {
		cl := clip.Rect(r.Add(shift)).Push(ops)
		off := op.Offset(at.Min.Add(shift)).Push(ops)
		pic.Add(ops)
		paint.PaintOp{}.Add(ops)
		off.Pop()
		cl.Pop()
	}
}

// rectsLess is r less each of holes, as rectangles that do not overlap.
func rectsLess(r image.Rectangle, holes []image.Rectangle) []image.Rectangle {
	out := []image.Rectangle{r}
	for _, h := range holes {
		var next []image.Rectangle
		for _, p := range out {
			c := h.Intersect(p)
			if c.Empty() {
				next = append(next, p)
				continue
			}
			for _, q := range []image.Rectangle{
				image.Rect(p.Min.X, p.Min.Y, p.Max.X, c.Min.Y),
				image.Rect(p.Min.X, c.Max.Y, p.Max.X, p.Max.Y),
				image.Rect(p.Min.X, c.Min.Y, c.Min.X, c.Max.Y),
				image.Rect(c.Max.X, c.Min.Y, p.Max.X, c.Max.Y),
			} {
				if !q.Empty() {
					next = append(next, q)
				}
			}
		}
		out = next
	}
	return out
}

// surfaceDrawnFrame is a terminal's surface frame as drawn into the canvas.
type surfaceDrawnFrame struct {
	term  *glterm.Terminal
	frame uint64
}

// paintKept paints the bands as last painted, at at, for an image that has
// not changed since: nothing is compared or copied.
func (b *bands) paintKept(ops *op.Ops, at image.Point) {
	for i := range b.ops {
		r := image.Rect(0, i*b.h, b.size.X, min((i+1)*b.h, b.size.Y))
		off := op.Offset(at.Add(r.Min)).Push(ops)
		cl := clip.Rect(image.Rectangle{Max: r.Size()}).Push(ops)
		b.ops[i].Add(ops)
		paint.PaintOp{}.Add(ops)
		cl.Pop()
		off.Pop()
	}
}
