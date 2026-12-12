//go:build unix || js

package glterm

import (
	"errors"
	"image"
	"image/draw"
	"os"
	"sync"
	"syscall"
)

// TabSurface is a tab's area taken over by a program running in this process
// in that tab: it shows the images the program presents instead of cells,
// and the pointer and keys go to the program as events. Ctrl+C and Ctrl+\
// still reach the tab's terminal, so the shell interrupts the program as it
// would any other. The cells come back when the surface closes, which the
// window does by itself once the command that opened it ends or the tab goes.
type TabSurface struct {
	sess   *Session
	events chan TabSurfaceEvent
	done   chan struct{}

	mu     sync.Mutex
	closed bool
	shown  *image.RGBA // what the tab shows, the program's frames copied in
	size   image.Point // the tab's area, in device pixels
	scale  float32
}

// TabSurfaceEventKind says which of a TabSurfaceEvent's fields is set.
type TabSurfaceEventKind int

// The kinds of event.
const (
	// TabSurfacePointer is a pointer event in Mouse, at device pixels of the
	// surface.
	TabSurfacePointer TabSurfaceEventKind = iota
	// TabSurfaceKey is a key press in Key, typed text included, a rune at a
	// time.
	TabSurfaceKey
	// TabSurfaceResize is a new size in Size and Scale.
	TabSurfaceResize
)

// TabSurfaceEvent is input for a surface, or news of its size.
type TabSurfaceEvent struct {
	Kind  TabSurfaceEventKind
	Mouse MouseEvent
	Key   KeyEvent
	Size  image.Point
	Scale float32
}

// tabSurfaceEventsQueued is how many events wait for a program that is busy.
// More are dropped rather than stall the window.
const tabSurfaceEventsQueued = 256

// ErrTabSurfaceNone is TabSurfaceOpen's error for a terminal that is not a
// tab of a window in this process.
var ErrTabSurfaceNone = errors.New("glterm: not a window's tab in this process")

// ErrTabSurfaceTaken is TabSurfaceOpen's error for a tab whose surface is
// already open.
var ErrTabSurfaceTaken = errors.New("glterm: the tab's surface is already open")

// sessionsByTerminal are the sessions of programs run in this process
// (StartFunc), by the device number of the pty each was handed.
var sessionsByTerminal sync.Map

// terminalDevice is the device number of the terminal f is open on.
func terminalDevice(f *os.File) (uint64, bool) {
	fi, err := f.Stat()
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || fi.Mode()&os.ModeCharDevice == 0 {
		return 0, false
	}
	return uint64(st.Rdev), true //nolint:gosec,unconvert // int32 on some systems, a device number either way
}

// TabSurfaceOpen takes over the area of the tab whose program was handed
// tty, or a copy of it. It fails with ErrTabSurfaceNone when tty is no tab's,
// as for a program run in another terminal, which can then draw cells.
func TabSurfaceOpen(tty *os.File) (*TabSurface, error) {
	dev, ok := terminalDevice(tty)
	if !ok {
		return nil, ErrTabSurfaceNone
	}
	v, ok := sessionsByTerminal.Load(dev)
	if !ok {
		return nil, ErrTabSurfaceNone
	}
	return v.(*Session).surfaceOpen() //nolint:forcetypeassert // only sessions are stored
}

// surfaceOpen takes over the session's tab area for its program.
func (s *Session) surfaceOpen() (*TabSurface, error) {
	s.surfaceMu.Lock()
	defer s.surfaceMu.Unlock()
	if s.surface != nil {
		return nil, ErrTabSurfaceTaken
	}
	select {
	case <-s.done:
		return nil, ErrTabSurfaceNone
	default:
	}
	ts := &TabSurface{
		sess: s, events: make(chan TabSurfaceEvent, tabSurfaceEventsQueued), done: make(chan struct{}),
		size: s.surfaceSize, scale: s.surfaceScale,
	}
	ts.shown = image.NewRGBA(image.Rectangle{Max: ts.size})
	s.surface = ts
	s.changed()
	return ts, nil
}

// Size is the surface's size in device pixels, and how many of them make a
// density-independent pixel.
func (ts *TabSurface) Size() (image.Point, float32) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.size, ts.scale
}

// Events are the surface's input and resizes. The channel is closed when the
// surface is.
func (ts *TabSurface) Events() <-chan TabSurfaceEvent { return ts.events }

// Done is closed when the surface is.
func (ts *TabSurface) Done() <-chan struct{} { return ts.done }

// Present shows img, of which only the changed rectangles are copied, or all
// of it when changed is nil or img is not the size last presented. The
// program keeps img and may draw into it again once Present returns.
func (ts *TabSurface) Present(img *image.RGBA, changed []image.Rectangle) {
	ts.mu.Lock()
	if ts.closed {
		ts.mu.Unlock()
		return
	}
	b := img.Bounds()
	if ts.shown.Bounds() != b {
		ts.shown = image.NewRGBA(b)
		changed = nil
	}
	if changed == nil {
		changed = []image.Rectangle{b}
	}
	for _, r := range changed {
		r = r.Intersect(b)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			copy(ts.shown.Pix[ts.shown.PixOffset(r.Min.X, y):ts.shown.PixOffset(r.Max.X, y)], img.Pix[img.PixOffset(r.Min.X, y):img.PixOffset(r.Max.X, y)])
		}
	}
	ts.mu.Unlock()
	ts.sess.changed()
}

// Close gives the tab its cells back. It may be called more than once.
func (ts *TabSurface) Close() {
	s := ts.sess
	s.surfaceMu.Lock()
	if s.surface == ts {
		s.surface = nil
	}
	s.surfaceMu.Unlock()
	ts.mu.Lock()
	if !ts.closed {
		ts.closed = true
		close(ts.events)
		close(ts.done)
	}
	ts.mu.Unlock()
	s.changed()
}

// send queues e for the program, and drops it if the queue is full.
func (ts *TabSurface) send(e TabSurfaceEvent) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.closed {
		return
	}
	select {
	case ts.events <- e:
	default:
	}
}

// resize records the tab's new size and tells the program.
func (ts *TabSurface) resize(size image.Point, scale float32) {
	ts.mu.Lock()
	same := size == ts.size && scale == ts.scale
	ts.size, ts.scale = size, scale
	ts.mu.Unlock()
	if !same {
		ts.send(TabSurfaceEvent{Kind: TabSurfaceResize, Size: size, Scale: scale})
	}
}

// draw paints the last frame into dst, and the tab's background where the
// frame does not reach, as after a resize the program has not drawn for.
func (ts *TabSurface) draw(dst *image.RGBA, bg *image.Uniform) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	r := ts.shown.Bounds().Intersect(dst.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		copy(dst.Pix[dst.PixOffset(r.Min.X, y):dst.PixOffset(r.Max.X, y)], ts.shown.Pix[ts.shown.PixOffset(r.Min.X, y):ts.shown.PixOffset(r.Max.X, y)])
	}
	d := dst.Bounds()
	if r.Max.X < d.Max.X {
		draw.Draw(dst, image.Rect(r.Max.X, d.Min.Y, d.Max.X, d.Max.Y), bg, image.Point{}, draw.Src)
	}
	if r.Max.Y < d.Max.Y {
		draw.Draw(dst, image.Rect(d.Min.X, r.Max.Y, min(r.Max.X, d.Max.X), d.Max.Y), bg, image.Point{}, draw.Src)
	}
}

// surfaceShown is the session's open surface, or nil.
func (s *Session) surfaceShown() *TabSurface {
	s.surfaceMu.Lock()
	defer s.surfaceMu.Unlock()
	return s.surface
}

// surfaceResize records the tab's size for a surface, and gives it to the
// one open.
func (s *Session) surfaceResize(size image.Point, scale float32) {
	s.surfaceMu.Lock()
	s.surfaceSize, s.surfaceScale = size, scale
	ts := s.surface
	s.surfaceMu.Unlock()
	if ts != nil {
		ts.resize(size, scale)
	}
}

// surfaceClose closes the open surface, if any: its command has ended, or
// the session has.
func (s *Session) surfaceClose() {
	if ts := s.surfaceShown(); ts != nil {
		ts.Close()
	}
}

// SurfaceShown reports whether a program shows a TabSurface in the tab, which
// then takes the pointer, keys and touch as they come.
func (t *Terminal) SurfaceShown() bool { return t.surface() != nil }

// surfaceKey sends a key to the surface, except the interrupt and quit keys,
// which go to the terminal as typed so the shell interrupts the program.
func (t *Terminal) surfaceKey(ts *TabSurface, e KeyEvent) {
	if s := Encode(e, false); s == "\x03" || s == "\x1c" {
		t.Sess.Input(s)
		return
	}
	ts.send(TabSurfaceEvent{Kind: TabSurfaceKey, Key: e})
}

// surface is the open surface of the terminal's session, or nil.
func (t *Terminal) surface() *TabSurface {
	if t.Sess == nil {
		return nil
	}
	return t.Sess.surfaceShown()
}
