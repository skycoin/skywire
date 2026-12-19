//go:build (cgo && unix) || js

package gioterm

import (
	"math"
	"slices"
	"time"

	"github.com/0magnet/gio/f32"
	"github.com/0magnet/gio/io/pointer"

	"github.com/0magnet/progterm/glterm"
)

// longPress is how long a still finger is held to open the context menu,
// as a phone has no right button.
const longPress = 500 * time.Millisecond

// touch holds a finger's press back until it is known to be a tap, a long
// press that opens the menu, or a drag. A drag that leaves the slop mostly
// up or down scrolls, one line for each row the finger moves; any other drag
// selects. Forwarded at once, a press would clear the selection the menu is
// wanted for.
type touch struct {
	down    bool // pressed, and nothing sent yet
	menu    bool // the press opened the menu; the rest of the touch is dropped
	drag    bool // the press was sent, and the finger is selecting
	scroll  bool // the finger is scrolling
	at      f32.Point
	since   time.Time
	scrollY float32       // where the last scroll step was taken
	sel     selHandleDrag // a selection handle being dragged, kept across touches
}

// event takes a touch event at now, with slop the distance a finger may
// move and still be held and rowH the height of a row, and returns what the
// terminal is to be sent.
func (t *touch) event(e pointer.Event, now time.Time, slop, rowH float32) []glterm.MouseEvent {
	at := func(p f32.Point, b glterm.Button, a glterm.Action) glterm.MouseEvent {
		return glterm.MouseEvent{X: p.X, Y: p.Y, Button: b, Action: a, Mods: mods(e.Modifiers)}
	}
	switch e.Kind {
	case pointer.Press:
		*t = touch{down: true, at: e.Position, since: now, sel: t.sel}
		return nil
	case pointer.Drag, pointer.Move:
		if t.menu {
			return nil
		}
		if t.down {
			d := e.Position.Sub(t.at)
			if d.X*d.X+d.Y*d.Y < slop*slop {
				return nil
			}
			t.down = false
			if abs(d.Y) > abs(d.X) {
				t.scroll, t.scrollY = true, t.at.Y
				return t.scrollTo(e.Position, rowH)
			}
			t.drag = true
			return []glterm.MouseEvent{at(t.at, glterm.ButtonLeft, glterm.Press), at(e.Position, glterm.ButtonNone, glterm.Move)}
		}
		if t.scroll {
			return t.scrollTo(e.Position, rowH)
		}
		return []glterm.MouseEvent{at(e.Position, glterm.ButtonNone, glterm.Move)}
	case pointer.Release:
		var out []glterm.MouseEvent
		if t.down {
			out = append(out, at(t.at, glterm.ButtonLeft, glterm.Press))
		}
		if !t.menu && !t.scroll {
			// The finger may lift past the last move, and the selection ends there.
			if !t.down {
				out = append(out, at(e.Position, glterm.ButtonNone, glterm.Move))
			}
			out = append(out, at(e.Position, glterm.ButtonLeft, glterm.Release))
		}
		*t = touch{sel: t.sel}
		return out
	case pointer.Cancel:
		*t = touch{sel: t.sel}
	}
	return nil
}

// scrollTo sends a one line wheel step for each whole row the finger has
// moved since the last step. A finger moving down pulls earlier lines into
// view, which is the wheel turned up.
func (t *touch) scrollTo(p f32.Point, rowH float32) []glterm.MouseEvent {
	if rowH <= 0 {
		return nil
	}
	var out []glterm.MouseEvent
	for p.Y-t.scrollY >= rowH {
		t.scrollY += rowH
		out = append(out, glterm.MouseEvent{X: p.X, Y: p.Y, Button: glterm.WheelUp, Action: glterm.Press, Lines: 1})
	}
	for t.scrollY-p.Y >= rowH {
		t.scrollY -= rowH
		out = append(out, glterm.MouseEvent{X: p.X, Y: p.Y, Button: glterm.WheelDown, Action: glterm.Press, Lines: 1})
	}
	return out
}

func abs(v float32) float32 { return float32(math.Abs(float64(v))) }

// due reports when a held press becomes a long press, if one is waiting.
func (t *touch) due() (time.Time, bool) { return t.since.Add(longPress), t.down }

// expire is a press held still past longPress at now. As in Termux it selects
// the word under the finger, by a double click, and opens the menu by a right
// press above the word's row, or below its handles where there is no room;
// rowH is the height of a row and handle that of a handle.
func (t *touch) expire(now time.Time, rowH, handle float32) []glterm.MouseEvent {
	if !t.down || now.Before(t.since.Add(longPress)) {
		return nil
	}
	t.down, t.menu = false, true
	at := func(b glterm.Button, a glterm.Action) glterm.MouseEvent {
		return glterm.MouseEvent{X: t.at.X, Y: t.at.Y, Button: b, Action: a}
	}
	left, right := glterm.ButtonLeft, glterm.ButtonRight
	out := []glterm.MouseEvent{at(left, glterm.Press), at(left, glterm.Release), at(left, glterm.Press), at(left, glterm.Release)}
	menu := at(right, glterm.Press)
	if rowH > 0 {
		top := float32(int(t.at.Y/rowH)) * rowH
		// glterm's menu is three rows of 1.5 cells and half a cell.
		menu.Y = top - 5.5*rowH
		if menu.Y < 0 {
			menu.Y = top + rowH + handle
		}
	}
	return append(out, menu)
}

// abort ends the touch when a second finger makes it a pinch: a selection
// being dragged is let go, and nothing else is sent.
func (t *touch) abort() []glterm.MouseEvent {
	var out []glterm.MouseEvent
	if t.drag {
		out = append(out, glterm.MouseEvent{X: t.at.X, Y: t.at.Y, Button: glterm.ButtonLeft, Action: glterm.Release})
	}
	*t = touch{sel: t.sel}
	return out
}

// touchCancel ends every finger's gesture, for a pointer cancel or the window
// losing focus, after which Gio sends no release for a finger still down.
func touchCancel(term *glterm.Terminal, tch *touch, pin *pinch, sp *surfaceTouch) {
	for _, me := range tch.abort() {
		term.Mouse(me)
	}
	tch.sel = selHandleDrag{}
	pin.reset()
	out := sp.event(pointer.Event{Kind: pointer.Cancel, Source: pointer.Touch})
	for _, me := range out.mouse {
		term.Mouse(me)
	}
	if out.pinch != nil {
		term.Pinch(*out.pinch)
	}
}

// pinch scales the font with two fingers. From the second finger down until
// the last is up the touch is the pinch's, and no finger selects.
type pinch struct {
	at   map[pointer.ID]f32.Point
	down []pointer.ID // the fingers down, in the order they came
	on   bool
	d0   float32 // the fingers' distance when the second came down
	z0   float64 // the zoom then
}

// event takes a touch event and reports whether the pinch took it, setting
// *zoom as the fingers move.
func (p *pinch) event(e pointer.Event, zoom *float64) bool {
	if p.at == nil {
		p.at = map[pointer.ID]f32.Point{}
	}
	switch e.Kind {
	case pointer.Press:
		if _, ok := p.at[e.PointerID]; !ok {
			p.down = append(p.down, e.PointerID)
		}
		p.at[e.PointerID] = e.Position
	case pointer.Drag, pointer.Move:
		if _, ok := p.at[e.PointerID]; ok {
			p.at[e.PointerID] = e.Position
		}
	case pointer.Release:
		p.forget(e.PointerID)
	case pointer.Cancel:
		p.reset()
		return false
	}
	switch {
	case p.on && len(p.at) == 0:
		p.on = false
		return true
	case p.on:
		if len(p.at) == 2 {
			*zoom = glterm.PinchZoom(p.z0, p.d0, p.dist())
		}
		return true
	case len(p.at) == 2:
		p.on, p.d0, p.z0 = true, p.dist(), *zoom
		return true
	}
	return false
}

// eventAnywhere takes a touch event before it is routed by where it lands.
// While a pinch is on, every finger is the pinch's wherever it moves or lifts,
// and a finger lifted elsewhere is forgotten, so none stays down as a phantom.
func (p *pinch) eventAnywhere(e pointer.Event, zoom *float64) bool {
	if p.on {
		p.event(e, zoom)
		return true
	}
	if e.Kind == pointer.Release {
		p.forget(e.PointerID)
	}
	return false
}

// forget drops a finger that is up.
func (p *pinch) forget(id pointer.ID) {
	delete(p.at, id)
	p.down = slices.DeleteFunc(p.down, func(d pointer.ID) bool { return d == id })
}

// reset drops every finger and ends the pinch. Gio cancels the pointers when
// the window loses focus, as for Home, and sends no release for them after.
func (p *pinch) reset() {
	clear(p.at)
	p.down = p.down[:0]
	p.on = false
}

// dist is the distance between the first two fingers down.
func (p *pinch) dist() float32 {
	if len(p.down) < 2 {
		return 0
	}
	d := p.at[p.down[0]].Sub(p.at[p.down[1]])
	return float32(math.Hypot(float64(d.X), float64(d.Y)))
}

// keyboardOnPointer reports whether e brings up the on-screen keyboard. A
// finger on the terminal does only with a tap, as in Termux, so a scroll, a
// selection or a long press for the menu leaves it down; anything else does
// with a press.
func keyboardOnPointer(e pointer.Event, t *touch, onTerminal bool) bool {
	if e.Source != pointer.Touch || !onTerminal {
		return e.Kind == pointer.Press
	}
	return e.Kind == pointer.Release && t.down
}
