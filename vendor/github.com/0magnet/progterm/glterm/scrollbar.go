//go:build unix || js

package glterm

import (
	"image"
	"image/color"
	"image/draw"
)

// The scroll bar's colors: its track, and the thumb at rest and held.
var (
	scrollTrackBG = color.RGBA{0x16, 0x16, 0x16, 0xff}
	scrollThumbBG = color.RGBA{0x58, 0x58, 0x58, 0xff}
	scrollHeldBG  = color.RGBA{0x90, 0x90, 0x90, 0xff}
)

// scrollBarDrag is a press on the scroll bar that has not been let go.
type scrollBarDrag struct {
	held  bool
	thumb bool // the press took the thumb, and not the track
	grab  int  // from the thumb's top to where it was taken
}

// scrollBarWidth is what the scroll bar takes of the terminal's width over
// cells of g. It is kept free of cells even while there is nothing to scroll,
// so that the first line of scrollback does not wrap the text again.
func scrollBarWidth(g *Grid, scrollBar bool) int {
	if !scrollBar {
		return 0
	}
	return g.CellW
}

// scrollBarRects are the scroll bar's track and its thumb, and false when
// there is no scrollback. The session is locked.
func (t *Terminal) scrollBarRects() (track, thumb image.Rectangle, ok bool) {
	buf, rows := t.Sess.Term.Buffer(), t.Sess.Term.Rows()
	if !t.ScrollBar || buf.YBase == 0 || t.size.Empty() {
		return track, thumb, false
	}
	track = t.size
	track.Min.X = max(0, track.Max.X-scrollBarWidth(t.Grid, true))
	h := track.Dy()
	n := min(h, max(2*t.Grid.CellH, h*rows/(buf.YBase+rows)))
	thumb = track
	thumb.Min.Y = (h - n) * buf.YDisp / buf.YBase
	thumb.Max.Y = thumb.Min.Y + n
	return track, thumb, true
}

// scrollBarDraw paints the scroll bar into dst. The session is locked.
func (t *Terminal) scrollBarDraw(dst *image.RGBA) {
	track, thumb, ok := t.scrollBarRects()
	if !ok {
		return
	}
	c := scrollThumbBG
	if t.scrollDrag.held {
		c = scrollHeldBG
	}
	pad := max(1, track.Dx()/8)
	thumb.Min.X += pad
	thumb.Max.X -= pad
	draw.Draw(dst, track, &image.Uniform{scrollTrackBG}, image.Point{}, draw.Src)
	draw.Draw(dst, thumb, &image.Uniform{c}, image.Point{}, draw.Src)
}

// scrollBarMouse gives e to the scroll bar, and reports whether it took it.
// The thumb drags, and a press beside it scrolls a page that way. The session
// is locked.
func (t *Terminal) scrollBarMouse(e MouseEvent) bool {
	d, y := &t.scrollDrag, int(e.Y)
	track, thumb, ok := t.scrollBarRects()
	if d.held {
		switch {
		case e.Action == Release && e.Button == ButtonLeft:
			*d = scrollBarDrag{}
			return true
		case e.Action != Move:
			return false
		}
		if room := track.Dy() - thumb.Dy(); ok && d.thumb && room > 0 {
			buf := t.Sess.Term.Buffer()
			top := max(0, min(y-d.grab, room))
			t.scrollBy((top*buf.YBase+room/2)/room - buf.YDisp)
		}
		return true
	}
	if !ok || e.Action != Press || e.Button != ButtonLeft || int(e.X) < track.Min.X {
		return false
	}
	*d = scrollBarDrag{held: true, thumb: y >= thumb.Min.Y && y < thumb.Max.Y, grab: y - thumb.Min.Y}
	if !d.thumb {
		page := max(1, t.Sess.Term.Rows()-1)
		if y < thumb.Min.Y {
			page = -page
		}
		t.scrollBy(page)
	}
	return true
}
