//go:build js && wasm

// Package deskhost pkg/wasmhv/deskhost/desk_tour_js.go c3-vis-wasm
//
// The desk tour: a guided walk through the DESKTOP a visor serves — the
// launcher, the mesh browser, the shell, the shared filesystem, mail, the
// tab's identity, pairing, settings and install.
//
// It is deliberately NOT the tour of the hypervisor dashboard. That dashboard
// is an Angular app which the desk renders as a browser tab (vnet:8001), and it
// carries its own tour, launched from the ? button in its corner. The seam
// between the two is the subject of one step here, and of docs/tours.md.
//
// A tour of a window manager does not need an overlay. Every step names an app
// and the tour OPENS it, so the thing being described is on screen next to the
// text, in a real window the reader can poke at. Moving on closes what the
// step opened — but only if the reader has not taken it over: a window they
// moved, resized or typed into is theirs, and the tour leaves it alone.
package deskhost

import (
	"strconv"
	"syscall/js"
	"time"

	"github.com/0magnet/desk"
	winbox "github.com/0magnet/winbox-go"
)

const tourAppName = "tour"

// The dashboard with its own tour running, which is where this one hands off,
// on the same path: tour=short for the short one, tour=1 for every step.
const (
	dashboardTourFullURL  = "http://vnet:8001/angular/?embed=1&tour=1#/?embed=1"
	dashboardTourShortURL = "http://vnet:8001/angular/?embed=1&tour=short#/?embed=1"
)

// deskPanel is the taskbar, so the launcher step can open its menu.
var deskPanel *desk.Panel

func registerTourApp() {
	desk.Register(desk.App{
		Name: tourAppName, Title: "tour",
		Help:   "a guided walk through this desktop; tour short or tour full picks the path",
		Width:  460,
		Height: 430,
		Open: func(args []string) (desk.Pane, error) {
			p := &tourPane{}
			if len(args) > 0 && (args[0] == tourPathShort || args[0] == tourPathFull) {
				p.path = args[0]
			}
			return p, nil
		},
	})
}

// tourStep is one screen of the walk. body is a small HTML fragment — the same
// vocabulary the other panes use, so <b>, <i> and <code> are all it needs.
type tourStep struct {
	id    string
	title string
	body  string

	// app, when set, is the desk app this step is about. Entering the step
	// opens it; leaving closes it again unless the reader has touched it.
	app  string
	args []string
}

// tourSteps joins the words in desk-tour.md to the app each step opens
// (tourApps). The file is embedded and checked by
// TestDeskTourTextMatchesWiring, so a parse error here means a build that
// skipped its tests; the tour then shows the error as its only step.
func tourSteps() []tourStep {
	texts, err := parseDeskTour(deskTourMD)
	if err != nil {
		return []tourStep{{title: "tour", body: err.Error()}}
	}
	steps := make([]tourStep, 0, len(texts))
	for _, t := range texts {
		s := tourStep{id: t.id, title: t.title, body: t.body}
		if w := tourApps[t.id]; len(w) > 0 {
			s.app, s.args = w[0], w[1:]
		}
		steps = append(steps, s)
	}
	return steps
}

// tourPane renders one step at a time and owns whatever window the current step
// opened.
type tourPane struct {
	steps []tourStep
	i     int

	// path is tourPathShort or tourPathFull, and empty until the reader picks
	// one on the first step. Until then steps holds every step.
	path string

	doc  js.Value
	root js.Value

	// opened is the window the current step launched, and openedAt the state it
	// was in when we launched it. If the window still looks that way when we
	// leave the step, the reader never touched it and it is ours to close.
	opened   *winbox.WinBox
	openedAt windowMark

	funcs []js.Func
}

// windowMark is the little of a window's state that tells us whether the reader
// has adopted it. Position and size cover moving, resizing and docking; the
// three flags cover minimizing, maximizing and going full-screen. Between them
// that is every way the desk lets someone claim a window.
type windowMark struct {
	x, y, w, h       float64
	min, max, fullsc bool
}

func markOf(w *winbox.WinBox) windowMark {
	if w == nil {
		return windowMark{}
	}

	return windowMark{
		x: w.X, y: w.Y, w: w.Width, h: w.Height,
		min: w.Min, max: w.Max, fullsc: w.Full,
	}
}

func (p *tourPane) Mount(el js.Value) error {
	p.doc = js.Global().Get("document")
	p.root = el
	p.steps = tourSteps()
	if p.path != "" {
		p.steps = tourStepsOnPath(p.steps, p.path)
	}
	p.root.Get("style").Set("cssText", paneCSS)
	p.render()

	return nil
}

// tourStepsOnPath keeps the steps that belong to the path, in their order.
func tourStepsOnPath(steps []tourStep, path string) []tourStep {
	out := make([]tourStep, 0, len(steps))
	for _, s := range steps {
		if tourStepOnPath(s.id, path) {
			out = append(out, s)
		}
	}
	return out
}

// pathChoose fixes the path from the first step and moves on to the next one.
func (p *tourPane) pathChoose(path string) {
	p.path = path
	p.steps = tourStepsOnPath(tourSteps(), path)
	p.go2(1)
}

// showMenu opens or closes the taskbar's app menu. The tour only ever closes a
// menu it opened itself.
func (p *tourPane) showMenu(open bool) {
	if deskPanel == nil {
		return
	}
	if open {
		// After the click that got here has finished, or the desk's
		// click-outside handler closes the menu straight away.
		go func() {
			time.Sleep(50 * time.Millisecond)
			if p.steps[p.i].id == "launcher" {
				deskPanel.OpenMenu()
			}
		}()
	} else if p.steps[p.i].id == "launcher" {
		deskPanel.CloseMenu()
	}
}

func (p *tourPane) Close() {
	p.showMenu(false)
	p.closeOpened()
	for _, f := range p.funcs {
		f.Release()
	}
	p.funcs = nil
}

// closeOpened drops the window the current step opened, unless the reader has
// moved or resized it since. force is never passed: a pane that refuses to
// close (an editor with unsaved work, say) has a reason, and the tour is not it.
func (p *tourPane) closeOpened() {
	if p.opened == nil {
		return
	}
	if markOf(p.opened) == p.openedAt {
		p.opened.Close(false)
	}
	p.opened = nil
}

func (p *tourPane) go2(n int) {
	if n < 0 || n >= len(p.steps) {
		return
	}
	p.closeOpened()
	p.showMenu(p.steps[n].id == "launcher")
	p.i = n
	if app := p.steps[n].app; app != "" {
		// A step whose app is not registered is not a failure. Not every desk
		// registers every app — the terminal needs a host serving the page, and
		// install is only offered where the desk can be installed — so the step
		// still renders and its text stands on its own without the window.
		if w, err := desk.Launch(app, p.steps[n].args...); err == nil && w != nil {
			p.opened = w
			p.openedAt = markOf(w)
		}
	}
	if n == len(p.steps)-1 {
		p.handOff()
	}
	p.render()
}

// handOff opens the dashboard with its own tour running. The window is not
// p.opened, so stepping back or closing this tour leaves it open.
func (p *tourPane) handOff() {
	u := dashboardTourFullURL
	if p.path == tourPathShort {
		u = dashboardTourShortURL
	}
	if _, err := desk.Launch("browser", u); err != nil {
		js.Global().Get("console").Call("warn", "tour: "+err.Error())
	}
}

func (p *tourPane) render() {
	step := p.steps[p.i]
	p.root.Set("innerHTML", "")

	// Until a path is chosen the total is not known, so no count is shown.
	if p.path != "" {
		count := paneEl(p.doc, "div", "float:right;opacity:.45;font-size:12px;letter-spacing:.04em", "")
		count.Set("textContent", strconv.Itoa(p.i+1)+" / "+strconv.Itoa(len(p.steps)))
		p.root.Call("appendChild", count)
	}

	h := paneEl(p.doc, "h3", "margin:.1em 0 .55em;font-size:16px;color:#fff", step.title)
	p.root.Call("appendChild", h)

	body := paneEl(p.doc, "div", "opacity:.92", "")
	body.Set("innerHTML", step.body)
	p.root.Call("appendChild", body)

	row := paneEl(p.doc, "div", "display:flex;gap:8px;margin-top:1.1em;align-items:center", "")
	if p.i > 0 {
		row.Call("appendChild", p.button("Back", func() { p.go2(p.i - 1) }))
	}
	row.Call("appendChild", paneEl(p.doc, "span", "flex:1", ""))
	if p.path == "" {
		short := len(tourStepsOnPath(p.steps, tourPathShort))
		row.Call("appendChild", p.button("Short tour ("+strconv.Itoa(short)+")", func() { p.pathChoose(tourPathShort) }))
		row.Call("appendChild", p.button("Full tour ("+strconv.Itoa(len(p.steps))+")", func() { p.pathChoose(tourPathFull) }))
	} else if p.i < len(p.steps)-1 {
		row.Call("appendChild", p.button("Next", func() { p.go2(p.i + 1) }))
	} else {
		// go2 already opened the dashboard tour. This reopens it if that
		// window was closed.
		row.Call("appendChild", p.button("Dashboard tour", p.handOff))
		// No "Done" button: this is a window, and the way to be done with a
		// window is its own close control. Saying so beats growing a second one.
		row.Call("appendChild", paneEl(p.doc,
			"span", "opacity:.5;font-size:12px", "close this window when you're done"))
	}
	p.root.Call("appendChild", row)
}

// button keeps its js.Func so Close can release it; paneButton allocates one
// per call and this pane rebuilds its buttons on every step.
func (p *tourPane) button(label string, onClick func()) js.Value {
	b := paneEl(p.doc, "button",
		"padding:6px 15px;font:inherit;cursor:pointer;background:#1d2632;color:#dbe6f3;"+
			"border:1px solid #33404f;border-radius:6px", label)
	fn := js.FuncOf(func(js.Value, []js.Value) any {
		go onClick()
		return nil
	})
	p.funcs = append(p.funcs, fn)
	b.Call("addEventListener", "click", fn)

	return b
}
