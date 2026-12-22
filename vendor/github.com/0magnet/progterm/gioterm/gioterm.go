//go:build (cgo && unix) || js

// Package gioterm is glterm's terminal in a Gio window: the same session,
// grid, selection and menu, with Gio as the platform layer underneath —
// window, input, clipboard and the on-screen keyboard.
package gioterm

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/0magnet/gio/app"
	"github.com/0magnet/gio/f32"
	"github.com/0magnet/gio/io/clipboard"
	"github.com/0magnet/gio/io/event"
	"github.com/0magnet/gio/io/input"
	"github.com/0magnet/gio/io/key"
	"github.com/0magnet/gio/io/pointer"
	"github.com/0magnet/gio/io/system"
	"github.com/0magnet/gio/io/transfer"
	"github.com/0magnet/gio/op"
	"github.com/0magnet/gio/op/clip"
	"github.com/0magnet/gio/op/paint"
	"github.com/0magnet/gio/unit"

	"github.com/0magnet/progterm/glterm"
)

// Run opens a Gio window running opt.Shell, and ends the process when the
// shell exits or the window closes: Gio's app.Main owns the main goroutine
// and never returns, so the window runs on another.
func Run(opt glterm.Options) error {
	f, err := glterm.LoadFont(opt.Font)
	if err != nil {
		fmt.Fprintf(os.Stderr, "progterm: font: %v, using %s\n", err, f.Family)
	}
	if opt.FontPt > 0 {
		f.Pt = opt.FontPt
	}
	if opt.Cols <= 0 || opt.Rows <= 0 {
		opt.Cols, opt.Rows = 100, 30
	}
	// A phone scrolls by touch, and a bar would take touches at its edge.
	opt.ScrollBar = runtime.GOOS != "android" && runtime.GOOS != "ios" && runtime.GOOS != "js"
	w := new(app.Window)
	// windowCloseRequested holds a close that OpenURL asked for until a frame
	// can act on it: on Android a shortcut that starts the app arrives before
	// the window exists, and closing it then does nothing.
	var windowCloseRequested atomic.Bool
	go func() {
		title := opt.Title
		if title == "" {
			title = "progterm"
		}
		// The size at the scale the screen asks for, checked at the first frame.
		size := image.Pt(800, 500)
		scr, scale := screen()
		opts := []app.Option{app.Title(title)}
		if opt.Icon != nil {
			opts = append(opts, app.Icon(opt.Icon))
		}
		if g, err := glterm.NewGridFont(f, f.Pt*glterm.DpPerPt()*float64(scale)); err == nil {
			size = opt.WindowSize(g, scr)
			// A phone's status and navigation bars sit on the window's edges.
			_, bg := g.Colors()
			c := color.NRGBA{R: bg.R, G: bg.G, B: bg.B, A: 0xff}
			opts = append(opts, app.StatusColor(c), app.NavigationColor(c))
		}
		w.Option(append(opts, app.Size(unit.Dp(float32(size.X)/scale), unit.Dp(float32(size.Y)/scale)))...)
		if err := loop(w, opt, f, &windowCloseRequested); err != nil {
			fmt.Fprintln(os.Stderr, "progterm:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}()
	if opt.OpenURL == nil {
		app.Main()
		return nil
	}
	for e := range app.Events {
		if u, ok := e.(app.URLEvent); ok && u.URL != nil {
			go func() {
				if opt.OpenURL(u.URL) {
					windowCloseRequested.Store(true)
					w.Perform(system.ActionClose)
					w.Invalidate()
				}
			}()
		}
	}
	return nil
}

// resizeSettle is how long a window size holds before the terminal takes it:
// the terminal reflows for each size, and a passing size narrower than the
// prompt leaves the cursor where the prompt was cut.
const resizeSettle = 150 * time.Millisecond

// clipboardBridge is glterm's Clipboard on Gio: reads and writes are commands
// a frame executes, so they are queued here and run at the next one. Gio has
// no primary selection; it is kept in the process.
type clipboardBridge struct {
	primary string
	write   *string
	read    func(string)
	w       *app.Window
}

func (c *clipboardBridge) Set(primary bool, text string) {
	if primary {
		c.primary = text
		return
	}
	c.write = &text
	c.w.Invalidate()
}

func (c *clipboardBridge) Get(primary bool, paste func(string)) {
	if primary {
		if c.primary != "" {
			paste(c.primary)
		}
		return
	}
	c.read = paste
	c.w.Invalidate()
}

func loop(w *app.Window, opt glterm.Options, f glterm.Font, windowCloseRequested *atomic.Bool) error {
	var (
		ops     op.Ops
		tag     = new(int) // the window's input target
		cb      = &clipboardBridge{w: w}
		grid    *glterm.Grid
		pxPerSp float32
		buttons pointer.Buttons // held before the last pointer event
		focused bool
		ts      glterm.Tabs
		area    image.Point // the terminal's part of the window
		// A new area is taken once it has held for resizeSettle, as a phone turning
		// over can pass a frame with the old size and the new insets.
		resizeTo image.Point
		resizeAt time.Time
		bar      *image.RGBA
		canvas   *image.RGBA // the terminal, drawn whole each frame
		// What Gio is given: the strip and the terminal by row, uploaded only
		// where they changed.
		barBands, termBands bands
		sized               bool // the window was made its size in cells
		ime                 imeMirror
		tch                 touch
		// zoom scales the font, by keys or a pinch. The terminals take a new
		// grid at once and are resized for it once it has held, as for an area.
		zoom       = 1.0
		gridZoom   float64
		sizedGrid  *glterm.Grid
		resizeGrid *glterm.Grid
		pin        pinch
		surfTouch  surfaceTouch // fingers on a program's surface
		// The volume buttons and the extra keys row above an on-screen
		// keyboard, labeled in a grid of their own size.
		phone        phoneModifiers
		keysImg      *image.RGBA
		keysBands    bands
		keysGrid     *glterm.Grid
		keysGridPxSp float32
		// closeForced lets a close the program asked for skip the
		// confirmation a running program would need.
		closeForced bool
		// surfaceDrawn is the surface frame the canvas holds, if any.
		surfaceDrawn surfaceDrawnFrame
	)
	pending := append([]glterm.Tab{{Shell: opt.Shell, Args: opt.Args, Run: opt.Run, RunStream: opt.RunStream}}, opt.Tabs...)
	defer ts.CloseAll()

	open := func(spec glterm.Tab, front bool) error {
		t, err := glterm.OpenTab(opt, spec, grid, area.X, area.Y, cb, w.Invalidate)
		if err != nil {
			return err
		}
		ts.Add(t, front)
		return nil
	}

	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			return e.Err

		case *app.ClosingEvent:
			// A close the program asked for goes ahead; the user's waits on a
			// running program's confirmation.
			if !closeForced && !ts.WindowClose() {
				e.Abort()
				w.Invalidate()
			}

		case app.FrameEvent:
			// Perform waits on this loop, so it runs beside it, once.
			if windowCloseRequested.CompareAndSwap(true, false) {
				closeForced = true
				go w.Perform(system.ActionClose)
			}
			gtx := app.NewContext(&ops, e)
			// The window less its insets: system bars, and an on-screen keyboard.
			size := gtx.Constraints.Max

			if grid == nil || e.Metric.PxPerSp != pxPerSp || zoom != gridZoom {
				g, err := glterm.NewGridFont(f, f.Pt*glterm.DpPerPt()*float64(e.Metric.PxPerSp)*zoom)
				if err != nil {
					return err
				}
				if grid == nil || e.Metric.PxPerSp != pxPerSp {
					area = image.Point{} // lay the terminals out again at the new size
				}
				// Drawn at once in the new size, resized when it has held.
				for _, t := range ts.List {
					t.Term.Grid = g
				}
				grid, pxPerSp, gridZoom = g, e.Metric.PxPerSp, zoom
			}
			if !sized {
				// A wrong guess is put right before a tab opens: a terminal
				// resized under a prompt can lose track of its cursor.
				sized = true
				scr, _ := screen()
				if want := opt.WindowSize(grid, scr); want != size {
					dp := func(px int) unit.Dp { return unit.Dp(float32(px) / e.Metric.PxPerDp) }
					w.Option(app.Size(dp(want.X), dp(want.Y)))
					e.Frame(gtx.Ops)
					w.Invalidate()
					continue
				}
			}
			ts.Scale = e.Metric.PxPerDp
			stripH := glterm.StripHeight(grid)
			if a := ts.Active(); a != nil && a.Term.SurfaceStripHidden() && ts.Confirm == nil {
				stripH = 0
			}
			keysH := 0
			if extraKeysShown(e.Insets.Bottom, &phone) {
				keysH = len(extraKeyRows) * e.Metric.Dp(extraKeyRowDp)
				if keysGrid == nil || keysGridPxSp != e.Metric.PxPerSp {
					g, err := glterm.NewGridFont(f, extraKeyLabelSp*float64(e.Metric.PxPerSp))
					if err != nil {
						return err
					}
					keysGrid, keysGridPxSp = g, e.Metric.PxPerSp
				}
			}
			keys := extraKeysArea{top: size.Y - keysH, size: image.Pt(size.X, keysH)}
			if a := image.Pt(size.X, max(1, size.Y-stripH-keysH)); a != area || grid != sizedGrid {
				if a != resizeTo || grid != resizeGrid {
					resizeTo, resizeGrid, resizeAt = a, grid, e.Now.Add(resizeSettle)
				}
				// The first layout, or one for a new font, is taken at once.
				if area == (image.Point{}) || !e.Now.Before(resizeAt) {
					area, sizedGrid = a, grid
					ts.Resize(grid, area.X, area.Y)
					canvas = nil
				} else {
					gtx.Execute(op.InvalidateCmd{At: resizeAt})
				}
			}

			for i, spec := range pending {
				if err := open(spec, i == 0); err != nil {
					if i == 0 {
						return fmt.Errorf("gioterm: %w", err)
					}
					fmt.Fprintln(os.Stderr, "progterm: tab:", err)
				}
			}
			pending = nil
			ts.Prune()
			if len(ts.List) == 0 {
				return nil
			}

			s := glterm.LayoutStrip(ts.Labels(), grid.CellW, size.X, stripH)
			newTab := func() {
				if err := open(glterm.Tab{Run: opt.Run, RunStream: opt.RunStream}, true); err != nil {
					fmt.Fprintln(os.Stderr, "progterm: tab:", err)
				}
			}

			// The whole window is the input target; the strip takes the
			// pointer above the terminal.
			whole := clip.Rect(image.Rectangle{Max: size}).Push(gtx.Ops)
			event.Op(gtx.Ops, tag)
			// No autocorrect or learning, and not HintPassword, which brings up a secure
			// keyboard on some phones that blocks screenshots.
			key.InputHintOp{Tag: tag, Hint: key.HintTerminal}.Add(gtx.Ops)
			if !focused {
				gtx.Execute(key.FocusCmd{Tag: tag})
				focused = true
			}
			windowClose := handle(gtx.Source, tag, &ts, s, stripH, keys, newTab, cb, &buttons, &ime, &tch, &pin, &surfTouch, &phone, &zoom, gtx.Now, grid, area)
			whole.Pop()
			if windowClose {
				return nil
			}

			if cb.write != nil {
				gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(*cb.write))})
				cb.write = nil
			}
			if cb.read != nil {
				gtx.Execute(clipboard.ReadCmd{Tag: tag})
			}

			// Input may have opened a tab, so lay the strip out again to draw it.
			s = glterm.LayoutStrip(ts.Labels(), grid.CellW, size.X, stripH)
			if bar == nil || bar.Bounds().Size() != image.Pt(size.X, stripH) {
				bar = image.NewRGBA(image.Rect(0, 0, size.X, stripH))
			}
			// Unclipped, so it is also what shows under the system bars, edge to edge.
			_, bg := grid.Colors()
			paint.Fill(gtx.Ops, color.NRGBA{R: bg.R, G: bg.G, B: bg.B, A: 0xff})
			if stripH > 0 {
				glterm.DrawStrip(bar, grid, &ts, s)
				barBands.paint(gtx.Ops, bar, image.Point{}, stripH)
			}

			if canvas == nil {
				canvas = image.NewRGBA(image.Rectangle{Max: area})
				surfaceDrawn = surfaceDrawnFrame{}
			}
			// A program's surface that has not presented since is not
			// drawn and compared again, as when only its image or layer moves.
			term := ts.Active().Term
			frame, surface := term.SurfaceFrame()
			kept := surfaceDrawnFrame{term, frame}
			if surface && ts.Confirm == nil && kept == surfaceDrawn && termBands.h == grid.CellH {
				termBands.paintKept(gtx.Ops, image.Pt(0, stripH))
			} else {
				term.Draw(canvas)
				if c := ts.Confirm; c != nil {
					glterm.DrawConfirm(canvas, grid, c, glterm.LayoutConfirm(c, grid, area))
				}
				termBands.paint(gtx.Ops, canvas, image.Pt(0, stripH), grid.CellH)
				surfaceDrawn = surfaceDrawnFrame{}
				if surface && ts.Confirm == nil {
					surfaceDrawn = kept
				}
			}
			if img := term.SurfaceImage(); img.Image != nil && ts.Confirm == nil {
				surfaceImagePaint(gtx.Ops, img, area, stripH)
			}
			selHandlesPaint(gtx.Ops, ts.Active().Term, image.Rectangle{Min: image.Pt(0, stripH), Max: image.Pt(area.X, stripH+area.Y)}, ts.Scale)
			layerPaint(gtx, ts.Active().Term.SurfaceLayer(), tag, image.Pt(0, stripH), area)
			// Over the terminal, which is drawn its old size until a new one holds.
			if keysH > 0 {
				if keysImg == nil || keysImg.Bounds().Size() != keys.size {
					keysImg = image.NewRGBA(image.Rectangle{Max: keys.size})
				}
				drawExtraKeys(keysImg, keysGrid, &phone)
				keysBands.paint(gtx.Ops, keysImg, image.Pt(0, keys.top), keysH)
			}
			e.Frame(gtx.Ops)
		}
	}
}

// handle reads the frame's input: tab shortcuts and the strip for the window,
// the rest for the current tab's terminal, which sees the pointer relative to
// its own top. While a close waits for confirmation, keys and presses on the
// terminal go to its dialog, and windowClose reports a window close confirmed.
func handle(src input.Source, tag *int, ts *glterm.Tabs, s glterm.Strip, stripH int, keys extraKeysArea, newTab func(), cb *clipboardBridge, held *pointer.Buttons, ime *imeMirror, tch *touch, pin *pinch, sp *surfaceTouch, phone *phoneModifiers, zoom *float64, now time.Time, grid *glterm.Grid, area image.Point) (windowClose bool) {
	slop, rowH := float32(grid.CellW), float32(grid.CellH)
	// press sends a key to the current terminal, unless it is a zoom or tab shortcut.
	press := func(ke glterm.KeyEvent) {
		if ts.Confirm != nil {
			windowClose = ts.ConfirmKey(ke) || windowClose
			src.Execute(op.InvalidateCmd{})
		} else if z, isZoom := glterm.ZoomKey(ke, *zoom); isZoom {
			*zoom = z
			src.Execute(op.InvalidateCmd{})
		} else if !ts.Shortcut(ke, newTab) {
			ts.Active().Term.Key(ke)
		}
	}
	filters := []event.Filter{
		key.FocusFilter{Target: tag},
		key.Filter{Focus: tag, Name: key.NameVolumeDown},
		key.Filter{Focus: tag, Name: key.NameVolumeUp},
		// Keys that are not text: named keys, and anything with Ctrl or Alt.
		// Plain typing comes as EditEvents, which an on-screen keyboard and an
		// input method also send.
		key.Filter{Focus: tag, Name: key.NameTab, Optional: key.ModShift | key.ModCtrl},
		// Back is taken so it never closes the terminal and the shell in it.
		// While a program shows its surface it stops the program instead.
		key.Filter{Focus: tag, Name: key.NameBack},
		key.Filter{Focus: tag, Name: "", Required: key.ModCtrl, Optional: key.ModShift | key.ModAlt},
		key.Filter{Focus: tag, Name: "", Required: key.ModAlt, Optional: key.ModShift},
		pointer.Filter{
			Target:  tag,
			Kinds:   pointer.Press | pointer.Release | pointer.Drag | pointer.Move | pointer.Scroll | pointer.Cancel,
			ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
		},
		transfer.TargetFilter{Target: tag, Type: "application/text"},
	}
	for _, n := range []key.Name{key.NameReturn, key.NameEnter, key.NameEscape, key.NameDeleteBackward,
		key.NameDeleteForward, key.NameUpArrow, key.NameDownArrow, key.NameLeftArrow, key.NameRightArrow,
		key.NameHome, key.NameEnd, key.NamePageUp, key.NamePageDown,
		key.NameF1, key.NameF2, key.NameF3, key.NameF4, key.NameF5, key.NameF6,
		key.NameF7, key.NameF8, key.NameF9, key.NameF10, key.NameF11, key.NameF12} {
		filters = append(filters, key.Filter{Focus: tag, Name: n, Optional: key.ModShift | key.ModCtrl | key.ModAlt})
	}
	// A surface that holds notes while keys are down hears their releases: the
	// typing keys taken as key events too, whose presses still come as text.
	releases := ts.Active().Term.SurfaceKeyReleases()
	if releases {
		for _, n := range typingKeyNames {
			filters = append(filters, key.Filter{Focus: tag, Name: n, Optional: key.ModShift})
		}
	}
	surface := ts.Active().Term.SurfaceShown()
	if surface {
		for _, n := range keypadTypingNames {
			filters = append(filters, key.Filter{Focus: tag, Name: n, Optional: key.ModShift})
		}
	}
	for _, me := range tch.expire(now, rowH, 2*selHandleRadiusDp*max(ts.Scale, 1)) {
		ts.Active().Term.Mouse(me)
	}
	for {
		ev, ok := src.Event(filters...)
		if !ok {
			break
		}
		t := ts.Active()
		switch ev := ev.(type) {
		case key.EditEvent:
			erase, typed := ime.edit(ev)
			if ime.keypadTyped(erase, typed) {
				// The surface already had this as the keypad key.
				ime.newLine()
				ime.report(src.Execute, tag)
				continue
			}
			if ts.Confirm != nil {
				for _, r := range typed {
					press(glterm.KeyEvent{Rune: r})
				}
				ime.newLine()
				ime.report(src.Execute, tag)
				continue
			}
			for range erase {
				t.Term.Key(glterm.KeyEvent{Key: glterm.KeyBackspace})
			}
			if pressed := phone.text(typed); pressed != nil {
				for _, ke := range pressed {
					press(ke)
				}
				// The input method keeps the text it typed; it is not edited again.
				ime.newLine()
				src.Execute(op.InvalidateCmd{})
			} else {
				t.Term.Text(typed)
			}
			ime.report(src.Execute, tag)
		case key.SnippetEvent, key.SelectionEvent:
			ime.report(src.Execute, tag)
		case key.FocusEvent:
			if !ev.Focus {
				phone.release()
				touchCancel(t.Term, tch, pin, sp)
				*held = 0
				if releases {
					// Keys held as the window lost the keyboard are let go, so none sticks.
					for _, n := range typingKeyNames {
						t.Term.KeyRelease(glterm.KeyEvent{Rune: []rune(strings.ToLower(string(n)))[0]})
					}
					for _, k := range []glterm.Key{glterm.KeyUp, glterm.KeyDown, glterm.KeyLeft, glterm.KeyRight} {
						t.Term.KeyRelease(glterm.KeyEvent{Key: k})
					}
				}
			}
		case key.Event:
			if phone.volume(ev) {
				continue
			}
			if surface && keypadTypingName(ev.Name) && ev.Modifiers&^key.ModShift == 0 {
				if ev.Keypad {
					// The surface gets the key, marked, and not the text it types.
					ke := glterm.KeyEvent{Rune: rune(ev.Name[0]), Mods: mods(ev.Modifiers) | glterm.Keypad}
					if ev.State == key.Press {
						ime.keypadPressed(string(ev.Name))
						press(ke)
					} else {
						ime.keypadPressed("")
						t.Term.KeyRelease(ke)
					}
					continue
				}
				if !releases || !typingKey(ev.Name) {
					continue // taken only for the keypad; its text comes as an EditEvent
				}
			}
			if releases && ev.State == key.Release {
				if typingKey(ev.Name) {
					t.Term.KeyRelease(glterm.KeyEvent{Rune: []rune(strings.ToLower(string(ev.Name)))[0]})
				} else if ke, ok := termKey(ev); ok {
					t.Term.KeyRelease(ke)
				}
				continue
			}
			if releases && typingKey(ev.Name) && ev.Modifiers&^key.ModShift == 0 {
				continue // its press comes as text
			}
			if ev.State != key.Press {
				continue
			}
			if ev.Name == key.NameBack {
				// While a program shows its surface, Back stops it as Ctrl+C does.
				if ts.Active().Term.SurfaceShown() {
					press(glterm.KeyEvent{Rune: 'c', Mods: glterm.Ctrl})
				}
				continue
			}
			if ev.Name == key.NameDeleteBackward {
				ime.backspace()
			} else {
				ime.newLine()
			}
			ime.report(src.Execute, tag)
			if ke, ok := termKey(ev); ok {
				if surface && ev.Keypad {
					ke.Mods |= glterm.Keypad // the keypad's Enter
				}
				press(phone.key(ke))
			}
		case pointer.Event:
			// A program's surface takes its taps; the strip still brings up
			// the keyboard, for its keys and Ctrl+C.
			surface := t.Term.SurfaceShown()
			// A cancel has no position, so it is not routed by one.
			if ev.Kind == pointer.Cancel {
				touchCancel(t.Term, tch, pin, sp)
				*held = 0
				src.Execute(op.InvalidateCmd{})
				continue
			}
			if ev.Source == pointer.Touch {
				if surface {
					pin.reset()
				} else if pin.eventAnywhere(ev, zoom) {
					*held = ev.Buttons
					src.Execute(op.InvalidateCmd{})
					continue
				}
			}
			if ev.Kind == pointer.Press {
				src.Execute(key.FocusCmd{Tag: tag})
			}
			if keyboardOnPointer(ev, tch, !surface && int(ev.Position.Y) >= stripH && (keys.size.Y == 0 || int(ev.Position.Y) < keys.top)) && (!surface || int(ev.Position.Y) < stripH) {
				src.Execute(key.SoftKeyboardCmd{Show: true})
			}
			if keys.size.Y > 0 && int(ev.Position.Y) >= keys.top && *held == 0 {
				if k, ok := extraKeyAt(keys.size, image.Pt(int(ev.Position.X), int(ev.Position.Y)-keys.top)); ok && ev.Kind == pointer.Press {
					switch {
					case k.ctrl:
						phone.ctrl = !phone.ctrl
					case k.alt:
						phone.alt = !phone.alt
					default:
						ime.newLine()
						ime.report(src.Execute, tag)
						press(phone.key(k.key))
					}
					src.Execute(op.InvalidateCmd{})
				}
				continue
			}
			if int(ev.Position.Y) < stripH && *held == 0 {
				if ev.Kind == pointer.Press {
					ts.StripPress(s, int(ev.Position.X), ev.Buttons.Contain(pointer.ButtonTertiary), newTab)
				}
				*held = ev.Buttons
				continue
			}
			ev.Position.Y -= float32(stripH)
			if ts.Confirm != nil {
				if ev.Kind == pointer.Press {
					at := image.Pt(int(ev.Position.X), int(ev.Position.Y))
					windowClose = ts.ConfirmPress(grid, area, at) || windowClose
					src.Execute(op.InvalidateCmd{})
				}
				*held = ev.Buttons
				continue
			}
			// On a surface one finger is a pointer, taps pressing and drags
			// moving, and two are the surface's pinch, not the terminal's.
			if ev.Source == pointer.Touch && surface {
				out := sp.event(ev)
				for _, me := range out.mouse {
					t.Term.Mouse(me)
				}
				if out.pinch != nil {
					t.Term.Pinch(*out.pinch)
				}
				*held = ev.Buttons
				continue
			}
			if !surface && tch.sel.event(ev, t.Term, ts.Scale) {
				*held = ev.Buttons
				src.Execute(op.InvalidateCmd{})
				continue
			}
			if ev.Source == pointer.Touch && !surface {
				if pinching := pin.on; pin.event(ev, zoom) {
					if !pinching {
						for _, me := range tch.abort() {
							t.Term.Mouse(me)
						}
					}
					*held = ev.Buttons
					src.Execute(op.InvalidateCmd{})
					continue
				}
				for _, me := range tch.event(ev, now, slop, rowH) {
					t.Term.Mouse(me)
				}
				*held = ev.Buttons
				continue
			}
			for _, me := range termMouse(ev, held, wheelNotchesOnly()) {
				t.Term.Mouse(me)
			}
		case transfer.DataEvent:
			if paste := cb.read; paste != nil {
				cb.read = nil
				r := ev.Open()
				b, err := io.ReadAll(r)
				r.Close() //nolint:errcheck,gosec // read in full above
				if err == nil && len(b) > 0 {
					paste(string(b))
				}
			}
		}
	}
	if p := sp.flush(); p != nil {
		ts.Active().Term.Pinch(*p)
	}
	if at, ok := tch.due(); ok {
		src.Execute(op.InvalidateCmd{At: at})
	}
	return windowClose
}

// names maps Gio's key names to glterm's.
var names = map[key.Name]glterm.Key{
	key.NameReturn: glterm.KeyEnter, key.NameEnter: glterm.KeyEnter, key.NameEscape: glterm.KeyEscape,
	key.NameDeleteBackward: glterm.KeyBackspace, key.NameDeleteForward: glterm.KeyDelete,
	key.NameTab: glterm.KeyTab, key.NameUpArrow: glterm.KeyUp, key.NameDownArrow: glterm.KeyDown,
	key.NameLeftArrow: glterm.KeyLeft, key.NameRightArrow: glterm.KeyRight,
	key.NameHome: glterm.KeyHome, key.NameEnd: glterm.KeyEnd, key.NamePageUp: glterm.KeyPageUp, key.NamePageDown: glterm.KeyPageDown,
	key.NameF1: glterm.KeyF1, key.NameF2: glterm.KeyF2, key.NameF3: glterm.KeyF3, key.NameF4: glterm.KeyF4,
	key.NameF5: glterm.KeyF5, key.NameF6: glterm.KeyF6, key.NameF7: glterm.KeyF7, key.NameF8: glterm.KeyF8,
	key.NameF9: glterm.KeyF9, key.NameF10: glterm.KeyF10, key.NameF11: glterm.KeyF11, key.NameF12: glterm.KeyF12,
}

// mods is Gio's modifiers as glterm's.
func mods(m key.Modifiers) glterm.Mods {
	var g glterm.Mods
	if m.Contain(key.ModShift) {
		g |= glterm.Shift
	}
	if m.Contain(key.ModCtrl) {
		g |= glterm.Ctrl
	}
	if m.Contain(key.ModAlt) {
		g |= glterm.Alt
	}
	if m.Contain(key.ModSuper) {
		g |= glterm.Meta
	}
	return g
}

// termKey is a Gio key press as glterm's KeyEvent.
func termKey(e key.Event) (glterm.KeyEvent, bool) {
	ke := glterm.KeyEvent{Mods: mods(e.Modifiers)}
	if e.Name == key.NameSpace {
		ke.Rune = ' '
		return ke, true
	}
	if k, ok := names[e.Name]; ok {
		ke.Key = k
		return ke, true
	}
	// A letter, digit or symbol held with Ctrl or Alt: Gio names it by the
	// character, upper case for letters.
	r, n := utf8.DecodeRuneInString(string(e.Name))
	if n == 0 || n != len(e.Name) {
		return ke, false
	}
	if r >= 'A' && r <= 'Z' && !e.Modifiers.Contain(key.ModShift) {
		r += 'a' - 'A'
	}
	ke.Rune = r
	return ke, true
}

// termMouse is a Gio pointer event as glterm's MouseEvents. Gio reports which
// buttons are held; a press or release is of the ones that changed. With
// notchesOnly a wheel step is a notch, and says no distance.
func termMouse(e pointer.Event, held *pointer.Buttons, notchesOnly bool) []glterm.MouseEvent {
	at := func(b glterm.Button, a glterm.Action) glterm.MouseEvent {
		return glterm.MouseEvent{X: e.Position.X, Y: e.Position.Y, Button: b, Action: a, Mods: mods(e.Modifiers)}
	}
	var out []glterm.MouseEvent
	switch e.Kind {
	case pointer.Press, pointer.Release:
		changed := e.Buttons ^ *held
		a := glterm.Press
		if e.Kind == pointer.Release {
			a = glterm.Release
		}
		for _, b := range []struct {
			g pointer.Buttons
			t glterm.Button
		}{{pointer.ButtonPrimary, glterm.ButtonLeft}, {pointer.ButtonSecondary, glterm.ButtonRight}, {pointer.ButtonTertiary, glterm.ButtonMiddle}} {
			if changed&b.g != 0 {
				out = append(out, at(b.t, a))
			}
		}
		if e.Source == pointer.Touch && len(out) == 0 {
			out = append(out, at(glterm.ButtonLeft, a))
		}
	case pointer.Drag, pointer.Move:
		out = append(out, at(glterm.ButtonNone, glterm.Move))
	case pointer.Scroll:
		if e.Scroll != (f32.Point{}) {
			b := glterm.WheelDown
			if e.Scroll.Y < 0 {
				b = glterm.WheelUp
			}
			m := at(b, glterm.Press)
			if m.Scroll = e.Scroll.Y; m.Scroll == 0 {
				m.Scroll = e.Scroll.X // Shift turns the wheel sideways
			}
			if notchesOnly {
				// The sign says the way, and Shift's sideways notch has only X.
				if m.Scroll < 0 {
					m.Button = glterm.WheelUp
				}
				m.Scroll = 0
			}
			out = append(out, m)
		}
	}
	*held = e.Buttons
	return out
}

// typingKeyNames are the keys that type a letter, a digit, a comma or a
// period, as Gio names them.
var typingKeyNames = func() []key.Name {
	var ns []key.Name
	for _, r := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789,." {
		ns = append(ns, key.Name(string(r)))
	}
	return ns
}()

// typingKey reports whether n is one of typingKeyNames.
func typingKey(n key.Name) bool {
	return len(n) == 1 && strings.ContainsAny(string(n), "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789,.")
}

// keypadTypingNames are the keys on the numeric keypad that type a
// character, as Gio names them and their twins on the main keyboard.
var keypadTypingNames = func() []key.Name {
	var ns []key.Name
	for _, r := range keypadTypingChars {
		ns = append(ns, key.Name(string(r)))
	}
	return ns
}()

const keypadTypingChars = "0123456789.+-*/"

// keypadTypingName reports whether n is one of keypadTypingNames.
func keypadTypingName(n key.Name) bool {
	return len(n) == 1 && strings.ContainsAny(string(n), keypadTypingChars)
}
