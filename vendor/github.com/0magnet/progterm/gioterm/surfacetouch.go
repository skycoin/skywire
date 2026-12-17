//go:build (cgo && unix) || js

package gioterm

import (
	"math"

	"github.com/0magnet/gio/f32"
	"github.com/0magnet/gio/io/pointer"

	"github.com/0magnet/progterm/glterm"
)

// surfaceTouch is the fingers on a program's surface. One finger is the
// pointer, pressing, dragging and letting go. A second finger turns the two
// into a pinch, and the fingers left after it are dropped until all are up.
type surfaceTouch struct {
	down     []pointer.ID // the fingers down, in the order they came
	at       map[pointer.ID]f32.Point
	pinching bool
	dropping bool // a pinch ended with fingers still down
	// moved is a pinch's fingers moved since the last flush. Android reports
	// each finger of a move as its own event, so a pinch read between them
	// would see one finger moved and the other not.
	moved bool
}

// surfaceTouchOut is what the surface is sent for a touch event: pointer
// events, or a pinch.
type surfaceTouchOut struct {
	mouse []glterm.MouseEvent
	pinch *glterm.PinchEvent
}

// event takes a touch event on the surface.
func (s *surfaceTouch) event(e pointer.Event) surfaceTouchOut {
	if s.at == nil {
		s.at = map[pointer.ID]f32.Point{}
	}
	mouse := func(a glterm.Action, b glterm.Button) surfaceTouchOut {
		return surfaceTouchOut{mouse: []glterm.MouseEvent{{X: e.Position.X, Y: e.Position.Y, Button: b, Action: a, Mods: mods(e.Modifiers)}}}
	}
	switch e.Kind {
	case pointer.Press:
		if _, ok := s.at[e.PointerID]; !ok {
			s.down = append(s.down, e.PointerID)
		}
		s.at[e.PointerID] = e.Position
		switch {
		case s.dropping || s.pinching:
			return surfaceTouchOut{}
		case len(s.down) == 1:
			return mouse(glterm.Press, glterm.ButtonLeft)
		}
		s.pinching = true
		return s.pinchOut(glterm.PinchStart)
	case pointer.Drag, pointer.Move:
		if _, ok := s.at[e.PointerID]; !ok {
			return surfaceTouchOut{}
		}
		s.at[e.PointerID] = e.Position
		switch {
		case s.pinching:
			s.moved = true
			return surfaceTouchOut{}
		case s.dropping || e.PointerID != s.down[0]:
			return surfaceTouchOut{}
		}
		return mouse(glterm.Move, glterm.ButtonNone)
	case pointer.Release, pointer.Cancel:
		if _, ok := s.at[e.PointerID]; !ok && e.Kind == pointer.Release {
			return surfaceTouchOut{}
		}
		var out surfaceTouchOut
		switch {
		case s.pinching:
			out = s.pinchOut(glterm.PinchEnd)
			s.pinching, s.dropping, s.moved = false, true, false
		case !s.dropping && len(s.down) > 0 && e.PointerID == s.down[0]:
			out = mouse(glterm.Release, glterm.ButtonLeft)
		}
		s.lift(e.PointerID, e.Kind == pointer.Cancel)
		if len(s.down) == 0 {
			s.dropping = false
		}
		return out
	}
	return surfaceTouchOut{}
}

// lift forgets a finger, or every finger for a cancel.
func (s *surfaceTouch) lift(id pointer.ID, all bool) {
	if all {
		s.down = s.down[:0]
		clear(s.at)
		return
	}
	delete(s.at, id)
	for i, d := range s.down {
		if d == id {
			s.down = append(s.down[:i], s.down[i+1:]...)
			break
		}
	}
}

// pinchOut is the pinch of the first two fingers down, at phase.
func (s *surfaceTouch) pinchOut(phase glterm.PinchPhase) surfaceTouchOut {
	if len(s.down) < 2 {
		return surfaceTouchOut{pinch: &glterm.PinchEvent{Phase: phase}}
	}
	a, b := s.at[s.down[0]], s.at[s.down[1]]
	d := a.Sub(b)
	return surfaceTouchOut{pinch: &glterm.PinchEvent{
		Phase: phase,
		X:     (a.X + b.X) / 2,
		Y:     (a.Y + b.Y) / 2,
		Dist:  float32(math.Hypot(float64(d.X), float64(d.Y))),
	}}
}

// flush is the pinch's move once every finger of the frame's events has
// been read, if its fingers moved.
func (s *surfaceTouch) flush() *glterm.PinchEvent {
	if !s.pinching || !s.moved {
		return nil
	}
	s.moved = false
	return s.pinchOut(glterm.PinchMove).pinch
}
