//go:build (cgo && unix) || js

package gioterm

import (
	"image"
	"image/color"

	"github.com/0magnet/gio/f32"
	"github.com/0magnet/gio/io/pointer"
	"github.com/0magnet/gio/op"
	"github.com/0magnet/gio/op/clip"
	"github.com/0magnet/gio/op/paint"

	"github.com/0magnet/progterm/glterm"
)

// selHandleRadiusDp is a selection handle's radius, about Termux's.
const selHandleRadiusDp = 11

var selHandleColor = color.NRGBA{R: 0x4a, G: 0x90, B: 0xd9, A: 0xff}

// selHandleDrag is a finger moving one end of the selection by its handle,
// as in Termux. The end follows the finger at the distance it was grabbed
// from, so the finger stays under the text instead of over it.
type selHandleDrag struct {
	on     bool
	fixed  glterm.Pos // the end that stays
	offset f32.Point  // from the moving end's cell to the finger
	last   glterm.Pos
}

// selHandles are the two handles' centers in the terminal's pixels, and the
// cells they hold. ok is false when nothing is selected or the terminal shows
// a program's surface.
func selHandles(t *glterm.Terminal, scale float32) (start, end f32.Point, from, to glterm.Pos, rowTop func(glterm.Pos) float32, ok bool) {
	if t.SurfaceShown() {
		return
	}
	t.Sess.Lock()
	from, to, ok = t.Sel.Span(t.Sess.Term)
	top, cols := glterm.ViewportLine(t.Sess.Term), t.Sess.Term.Cols()
	t.Sess.Unlock()
	if !ok {
		return
	}
	cw, ch := float32(t.Grid.CellW), float32(t.Grid.CellH)
	r := selHandleRadiusDp * max(scale, 1)
	rowTop = func(p glterm.Pos) float32 { return float32(p.Line-top) * ch }
	start = f32.Pt(float32(from.Col)*cw-r, rowTop(from)+ch+r)
	end = f32.Pt(float32(to.Col+1)*cw+r, rowTop(to)+ch+r)
	// At the window's edges a handle is moved in, to be seen and grabbed.
	width := float32(cols) * cw
	start.X, end.X = max(start.X, r), min(end.X, width-r)
	return start, end, from, to, rowTop, true
}

// selHandlesPaint draws the handles over the terminal, which has area of the
// window: a handle of text scrolled out of view is not drawn over the tabs.
func selHandlesPaint(ops *op.Ops, t *glterm.Terminal, area image.Rectangle, scale float32) {
	start, end, _, _, _, ok := selHandles(t, scale)
	if !ok {
		return
	}
	r := selHandleRadiusDp * max(scale, 1)
	defer clip.Rect(area).Push(ops).Pop()
	// A teardrop: a circle with a square corner pointing at the selection's end.
	drop := func(c f32.Point, corner image.Point) {
		c.Y += float32(area.Min.Y)
		circle := image.Rect(int(c.X-r), int(c.Y-r), int(c.X+r), int(c.Y+r))
		paint.FillShape(ops, selHandleColor, clip.Ellipse(circle).Op(ops))
		sq := image.Rectangle{Min: image.Pt(int(c.X), int(c.Y)), Max: image.Pt(int(c.X)+corner.X*int(r), int(c.Y)+corner.Y*int(r))}.Canon()
		paint.FillShape(ops, selHandleColor, clip.Rect(sq).Op())
	}
	drop(start, image.Pt(1, -1))
	drop(end, image.Pt(-1, -1))
}

// event takes a touch on the terminal, relative to its top, and reports
// whether a handle took it.
func (d *selHandleDrag) event(e pointer.Event, t *glterm.Terminal, scale float32) bool {
	if e.Source != pointer.Touch {
		return false
	}
	cw, ch := float32(t.Grid.CellW), float32(t.Grid.CellH)
	switch e.Kind {
	case pointer.Press:
		start, end, from, to, rowTop, ok := selHandles(t, scale)
		if !ok {
			return false
		}
		r := selHandleRadiusDp * max(scale, 1) * 1.6
		near := func(c f32.Point) bool {
			v := e.Position.Sub(c)
			return v.X*v.X+v.Y*v.Y <= r*r
		}
		cell := func(p glterm.Pos) f32.Point {
			return f32.Pt((float32(p.Col)+0.5)*cw, rowTop(p)+ch/2)
		}
		switch {
		case near(end):
			*d = selHandleDrag{on: true, fixed: from, offset: e.Position.Sub(cell(to)), last: to}
		case near(start):
			*d = selHandleDrag{on: true, fixed: to, offset: e.Position.Sub(cell(from)), last: from}
		default:
			return false
		}
		t.Menu.Close()
		return true
	case pointer.Drag, pointer.Move:
		if !d.on {
			return false
		}
		p := e.Position.Sub(d.offset)
		t.Sess.Lock()
		term := t.Sess.Term
		col := max(0, min(int(p.X/cw), term.Cols()-1))
		row := max(0, min(int(p.Y/ch), term.Rows()-1))
		at := glterm.Pos{Line: glterm.ViewportLine(term) + row, Col: col}
		// One cell on its own is an empty selection by character; keep two.
		if at != d.fixed && at != d.last {
			d.last = at
			t.Select(d.fixed, at)
		}
		t.Sess.Unlock()
		return true
	case pointer.Release, pointer.Cancel:
		if !d.on {
			return false
		}
		d.on = false
		t.Sess.Lock()
		text := t.Sel.Text(t.Sess.Term)
		t.Sess.Unlock()
		if text != "" && t.Clip != nil {
			t.Clip.Set(true, text) // what is selected is the primary selection
		}
		// The menu opens again, above the selection or below its handles.
		if _, _, from, to, rowTop, ok := selHandles(t, scale); ok {
			y := rowTop(from) - 5.5*ch
			if y < 0 {
				y = rowTop(to) + ch + 2*selHandleRadiusDp*max(scale, 1)
			}
			t.Mouse(glterm.MouseEvent{X: float32(from.Col) * cw, Y: y, Button: glterm.ButtonRight, Action: glterm.Press})
		}
		return true
	}
	return false
}
