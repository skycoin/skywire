package xterm

// dirtyRect is the part of a texture that changed since it was last uploaded.
type dirtyRect struct {
	all            bool
	x0, y0, x1, y1 int
	any            bool
}

// add marks a w by h rectangle at x, y as changed.
func (d *dirtyRect) add(x, y, w, h int) {
	if d.all || w <= 0 || h <= 0 {
		return
	}
	if !d.any {
		d.x0, d.y0, d.x1, d.y1, d.any = x, y, x+w, y+h, true
		return
	}
	d.x0, d.y0 = min(d.x0, x), min(d.y0, y)
	d.x1, d.y1 = max(d.x1, x+w), max(d.y1, y+h)
}

// markAll says the whole texture changed, as when it was cleared or resized.
func (d *dirtyRect) markAll() { *d = dirtyRect{all: true} }

// take returns what to upload and starts over. A zero width means nothing.
func (d *dirtyRect) take() (all bool, x, y, w, h int) {
	t := *d
	*d = dirtyRect{}
	if t.all {
		return true, 0, 0, 0, 0
	}
	if !t.any {
		return false, 0, 0, 0, 0
	}
	return false, t.x0, t.y0, t.x1 - t.x0, t.y1 - t.y0
}
