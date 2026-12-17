//go:build unix || js

package glterm

import (
	"errors"
	"image"
	"image/draw"
	"os"
	"sync"
	"sync/atomic"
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
	layer  any // drawn by the window over the frames (LayerSet)
	// image is drawn by the window over the frames (ImageSet).
	image TabSurfaceImage
	// stripHidden gives the tab the strip's room too (StripHiddenSet).
	stripHidden bool
	// keyReleases sends it TabSurfaceKeyRelease events (KeyReleasesSet).
	keyReleases bool
	// frames is the surfaceFrames count at its last frame presented.
	frames uint64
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
	// TabSurfaceKeyRelease is a key let go, in Key, for a surface that asked
	// for releases (KeyReleasesSet). A window that cannot tell sends none.
	TabSurfaceKeyRelease
	// TabSurfacePinch is two fingers on the surface, in Pinch. A window
	// without touch sends none.
	TabSurfacePinch
)

// TabSurfaceEvent is input for a surface, or news of its size.
type TabSurfaceEvent struct {
	Kind  TabSurfaceEventKind
	Mouse MouseEvent
	Key   KeyEvent
	Pinch PinchEvent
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
	ts.frames = surfaceFrames.Add(1)
	s.surface = ts
	s.surfaceEarly = !s.commandRunning.Load()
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
	ts.frames = surfaceFrames.Add(1)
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

// surfaceMarkCommand notes that the session has read the C mark of the
// command that opened the surface.
func (s *Session) surfaceMarkCommand() {
	s.surfaceMu.Lock()
	s.surfaceEarly = false
	s.surfaceMu.Unlock()
}

// surfaceCloseEnded closes the open surface on an A, B or D mark: its command
// has ended. A surface opened before the session read its command's C mark
// stays open, since the marks before that C are a prompt's that the session
// had not read yet, such as a first command run as the shell starts.
func (s *Session) surfaceCloseEnded() {
	s.surfaceMu.Lock()
	ts := s.surface
	if s.surfaceEarly {
		ts = nil
	}
	s.surfaceMu.Unlock()
	if ts != nil {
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

// Pinch sends the surface in the tab two fingers' pinch, if one shows.
func (t *Terminal) Pinch(e PinchEvent) {
	if ts := t.surface(); ts != nil {
		ts.send(TabSurfaceEvent{Kind: TabSurfacePinch, Pinch: e})
	}
}

// Interrupt types Ctrl+C at the tab's terminal, as the key would, so the
// shell stops the program: for a button that does what the key does.
func (ts *TabSurface) Interrupt() { ts.sess.Input("\x03") }

// surface is the open surface of the terminal's session, or nil.
func (t *Terminal) surface() *TabSurface {
	if t.Sess == nil {
		return nil
	}
	return t.Sess.surfaceShown()
}

// LayerSet gives the window something to draw over the surface's frames
// with its own toolkit each time it paints the tab, such as windows around
// parts of the frame. gioterm takes a gioterm.SurfaceLayer; a window that
// has no toolkit, as x11term, ignores it. Nil takes it away.
func (ts *TabSurface) LayerSet(l any) {
	ts.mu.Lock()
	ts.layer = l
	ts.mu.Unlock()
	ts.sess.changed()
}

// Layer is what LayerSet gave, or nil.
func (ts *TabSurface) Layer() any {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.layer
}

// Redraw asks the window to paint the tab again, for a layer that changed
// with no new frame.
func (ts *TabSurface) Redraw() { ts.sess.changed() }

// SurfaceLayer is what the program showing a TabSurface in the tab gave
// LayerSet, or nil.
func (t *Terminal) SurfaceLayer() any {
	if ts := t.surface(); ts != nil {
		return ts.Layer()
	}
	return nil
}

// TabSurfaceImage is an image a window draws over a surface's frames, as
// part of them and under the layer (TabSurface.ImageSet).
type TabSurfaceImage struct {
	// At is where the image goes, in the surface's pixels.
	At image.Rectangle
	// Image is what to draw. A window draws the kinds it knows (gioterm: a
	// glimage.Drawer, drawn on the GPU) and leaves others out, as x11term
	// leaves out all.
	Image any
	// Covers are parts of At where the frames stay on top, such as a
	// window the program draws in them.
	Covers []image.Rectangle
}

// ImageSet has the window draw img over the surface's frames, and draw it
// again now. An img with no Image takes it away.
func (ts *TabSurface) ImageSet(img TabSurfaceImage) {
	ts.mu.Lock()
	if ts.closed {
		ts.mu.Unlock()
		return
	}
	ts.image = img
	ts.mu.Unlock()
	ts.sess.changed()
}

// SurfaceImage is the image over the tab's surface, if any.
func (t *Terminal) SurfaceImage() TabSurfaceImage {
	ts := t.surface()
	if ts == nil {
		return TabSurfaceImage{}
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.image
}

// SurfaceFrame changes with each frame presented on the tab's surface, so
// a window can tell the surface is as it last drew it. ok is false with no
// surface.
func (t *Terminal) SurfaceFrame() (n uint64, ok bool) {
	ts := t.surface()
	if ts == nil {
		return 0, false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.frames, true
}

// surfaceFrames counts the frames presented on every surface, and the
// surfaces opened.
var surfaceFrames atomic.Uint64

// StripHiddenSet has the window leave its tab strip out while the surface
// shows in the current tab, so the surface has the whole window, as a page
// with no tabs has. The tabs' shortcuts still work. The strip comes back
// when the surface closes.
func (ts *TabSurface) StripHiddenSet(hidden bool) {
	ts.mu.Lock()
	ts.stripHidden = hidden
	ts.mu.Unlock()
	ts.sess.changed()
}

// SurfaceStripHidden reports whether the surface in the tab asked for the
// window's tab strip to be left out (TabSurface.StripHiddenSet).
func (t *Terminal) SurfaceStripHidden() bool {
	ts := t.surface()
	if ts == nil {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.stripHidden
}

// KeyReleasesSet asks the window to send TabSurfaceKeyRelease events, for a
// surface that holds something down while a key is, as a keyboard's notes.
func (ts *TabSurface) KeyReleasesSet(on bool) {
	ts.mu.Lock()
	ts.keyReleases = on
	ts.mu.Unlock()
	ts.sess.changed()
}

// SurfaceKeyReleases reports whether the surface in the tab asked for key
// releases (TabSurface.KeyReleasesSet).
func (t *Terminal) SurfaceKeyReleases() bool {
	ts := t.surface()
	if ts == nil {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.keyReleases
}

// KeyRelease sends the surface in the tab a key let go, if it asked for
// releases.
func (t *Terminal) KeyRelease(e KeyEvent) {
	if ts := t.surface(); ts != nil && t.SurfaceKeyReleases() {
		ts.send(TabSurfaceEvent{Kind: TabSurfaceKeyRelease, Key: e})
	}
}
