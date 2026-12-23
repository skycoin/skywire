// Package cxtcell binds github.com/gdamore/tcell/v3 for CX as the library
// tcell, sys/tcell. Each CX program draws on one screen of its own, the
// terminal its host gave it, the terminal of the process or a simulated one,
// and reads its keys. Library registers it with a cx built by
// cx.MainWithLibraries of skycoin-cx.
package cxtcell

import (
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/color"
	"github.com/gdamore/tcell/v3/vt"
	terminal "github.com/skycoin/skycoin-cx/t0-cx-library-terminal"
)

// The kinds of event EventRead returns.
const (
	EventKindNone         int32 = 0 // the timeout passed with no event
	EventKindKey          int32 = 1
	EventKindResize       int32 = 2
	EventKindScreenClosed int32 = 3 // no screen is open, or the terminal went away
)

// The colors of CellSet, CellGet and TextSet. A color from 0 to 0xFFFFFF is
// that RGB value, and ColorPaletteFirst plus n is color n of the 256 of the
// terminal palette, so 0x100000E is the aqua of tcell.
const (
	ColorDefault      int32 = -1
	ColorPaletteFirst int32 = 0x1000000
	ColorPaletteLast  int32 = ColorPaletteFirst + 255
)

// The attributes of CellSet and TextSet, added together. They are the
// Style constants of the terminal library, with StrikeThrough after them.
const (
	AttributeBold          int32 = 1
	AttributeDim           int32 = 2
	AttributeItalic        int32 = 4
	AttributeUnderline     int32 = 8
	AttributeBlink         int32 = 16
	AttributeReverse       int32 = 32
	AttributeStrikeThrough int32 = 64
)

// ScreenSimulatedColorCount is the color count of a simulated terminal, so
// an RGB color reads back unchanged.
const ScreenSimulatedColorCount = 1 << 24

// ProgramScreen is the screen of one CX program. One goroutine uses it, the
// run of its program. The functions on a nil ProgramScreen do what they do when
// no screen is open.
type ProgramScreen struct {
	screenOpened    tcell.Screen
	screenSimulated bool
	// screenProcess says screenOpened is the terminal of the process.
	screenProcess bool
	// screenKeysPosted holds the keys EventKeyPost queued, which EventRead
	// returns before the keys of the terminal.
	screenKeysPosted []*tcell.EventKey
	// screenStopRequested ends the wait of EventRead, nil for a program its
	// host does not stop.
	screenStopRequested *atomic.Bool
}

// screenProcessTaken says a program draws on the terminal of the process,
// which has room for one.
var screenProcessTaken atomic.Bool

// screenStopPollInterval is how often a waiting EventRead looks for a stop.
const screenStopPollInterval = 50 * time.Millisecond

// ScreenOpen opens host as the screen, the terminal the host of the program
// gave it, or the terminal of the process when host is nil. It reports success,
// with the problem when it fails, as when another program of the process draws
// on that terminal.
func (programScreen *ProgramScreen) ScreenOpen(host terminal.Screen) (bool, string) {
	if programScreen.screenOpened != nil {
		return false, "a tcell screen is already open"
	}
	if host != nil {
		screen, err := tcell.NewTerminfoScreenFromTty(&screenHostTty{screenHostTtyScreen: host})
		if err != nil {
			return false, err.Error()
		}
		return programScreen.screenStart(screen, false)
	}
	if !screenProcessTaken.CompareAndSwap(false, true) {
		return false, "another program draws on the terminal of the process"
	}
	screen, err := screenTerminalNew()
	if err != nil {
		screenProcessTaken.Store(false)
		return false, err.Error()
	}
	opened, problem := programScreen.screenStart(screen, false)
	programScreen.screenProcess = opened
	if !opened {
		screenProcessTaken.Store(false)
	}
	return opened, problem
}

// ScreenOpenSimulated opens a simulated terminal of columns by rows with 2^24
// colors as the screen. Nothing reaches the terminal of the process, and
// EventRead returns only the keys EventKeyPost queues and never waits.
func (programScreen *ProgramScreen) ScreenOpenSimulated(columns int32, rows int32) (bool, string) {
	if programScreen.screenOpened != nil {
		return false, "a tcell screen is already open"
	}
	if columns <= 0 || rows <= 0 {
		return false, "a simulated screen needs a positive size"
	}
	simulated := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(columns), Y: vt.Row(rows)}, vt.MockOptColors(ScreenSimulatedColorCount))
	screen, err := tcell.NewTerminfoScreenFromTty(simulated)
	if err != nil {
		return false, err.Error()
	}
	return programScreen.screenStart(screen, true)
}

func (programScreen *ProgramScreen) screenStart(screen tcell.Screen, simulated bool) (bool, string) {
	if err := screen.Init(); err != nil {
		return false, err.Error()
	}
	programScreen.screenOpened, programScreen.screenSimulated, programScreen.screenKeysPosted = screen, simulated, nil
	return true, ""
}

// ScreenClose gives the terminal back as it was. It does nothing when no
// screen is open, so cx calls it after every run of a program.
func (programScreen *ProgramScreen) ScreenClose() {
	if programScreen == nil || programScreen.screenOpened == nil {
		return
	}
	programScreen.screenOpened.Fini()
	if programScreen.screenProcess {
		screenProcessTaken.Store(false)
	}
	programScreen.screenOpened, programScreen.screenSimulated, programScreen.screenProcess, programScreen.screenKeysPosted = nil, false, false, nil
}

// ScreenSizeGet returns the columns and rows of the screen, 0 and 0 when
// none is open.
func (programScreen *ProgramScreen) ScreenSizeGet() (int32, int32) {
	if programScreen == nil || programScreen.screenOpened == nil {
		return 0, 0
	}
	columns, rows := programScreen.screenOpened.Size()
	return int32(columns), int32(rows)
}

// ScreenClear blanks every cell. The terminal changes at the next ScreenShow.
func (programScreen *ProgramScreen) ScreenClear() {
	if programScreen != nil && programScreen.screenOpened != nil {
		programScreen.screenOpened.Clear()
	}
}

// ScreenShow writes the cells that changed to the terminal, and under js/wasm
// lets the page paint them before the program goes on.
func (programScreen *ProgramScreen) ScreenShow() {
	if programScreen != nil && programScreen.screenOpened != nil {
		programScreen.screenOpened.Show()
		screenPaintYield(programScreen.screenSimulated)
	}
}

// ScreenRedraw writes every cell to the terminal again, as after a resize
// or when something else wrote to it.
func (programScreen *ProgramScreen) ScreenRedraw() {
	if programScreen != nil && programScreen.screenOpened != nil {
		programScreen.screenOpened.Sync()
	}
}

// CursorHide hides the cursor.
func (programScreen *ProgramScreen) CursorHide() {
	if programScreen != nil && programScreen.screenOpened != nil {
		programScreen.screenOpened.HideCursor()
	}
}

// CellSet puts the first character of text, a grapheme cluster, at column x
// and row y, counted from 0, and a space when text is empty.
func (programScreen *ProgramScreen) CellSet(x int32, y int32, text string, foreground int32, background int32, attributes int32) {
	if programScreen == nil || programScreen.screenOpened == nil {
		return
	}
	if text == "" {
		text = " "
	}
	programScreen.screenOpened.Put(int(x), int(y), text, styleOf(foreground, background, attributes))
}

// TextSet puts text from column x on row y, one cell per character and two
// for a wide one, up to the right edge, and returns the columns it used.
func (programScreen *ProgramScreen) TextSet(x int32, y int32, text string, foreground int32, background int32, attributes int32) int32 {
	if programScreen == nil || programScreen.screenOpened == nil {
		return 0
	}
	style := styleOf(foreground, background, attributes)
	column := int(x)
	for text != "" {
		var width int
		text, width = programScreen.screenOpened.Put(column, int(y), text, style)
		if width == 0 {
			break
		}
		column += width
	}
	return int32(column) - x
}

// CellGet returns the character and the style at column x and row y as the
// next ScreenShow shows them, "" for a blank cell or one outside the screen.
func (programScreen *ProgramScreen) CellGet(x int32, y int32) (string, int32, int32, int32) {
	if programScreen == nil || programScreen.screenOpened == nil {
		return "", ColorDefault, ColorDefault, 0
	}
	text, style, _ := programScreen.screenOpened.Get(int(x), int(y))
	if text == " " {
		text = ""
	}
	return text, colorCodeOf(style.GetForeground()), colorCodeOf(style.GetBackground()), attributesOf(style)
}

// EventKeyPost queues a key press as if the terminal had sent it, key a
// tcell.Key, character the rune of tcell.KeyRune and modifiers a
// tcell.ModMask. It reports false when no screen is open.
func (programScreen *ProgramScreen) EventKeyPost(key int32, character int32, modifiers int32) bool {
	if programScreen == nil || programScreen.screenOpened == nil {
		return false
	}
	text := ""
	if tcell.Key(key) == tcell.KeyRune {
		text = string(character)
	}
	programScreen.screenKeysPosted = append(programScreen.screenKeysPosted, tcell.NewEventKeyEx(tcell.Key(key), text, tcell.ModMask(modifiers), true, tcell.Key(key), 1))
	return true
}

// EventRead waits up to timeoutMilliseconds for a key press or a resize,
// forever when it is negative. It returns the kind, then for a key its
// tcell.Key, its rune when the key is tcell.KeyRune and its tcell.ModMask,
// and the size of the screen. A simulated screen never waits.
func (programScreen *ProgramScreen) EventRead(timeoutMilliseconds int32) (kind int32, key int32, character int32, modifiers int32, columns int32, rows int32) {
	if programScreen == nil || programScreen.screenOpened == nil {
		return EventKindScreenClosed, 0, 0, 0, 0, 0
	}
	if len(programScreen.screenKeysPosted) > 0 {
		event := programScreen.screenKeysPosted[0]
		programScreen.screenKeysPosted = programScreen.screenKeysPosted[1:]
		return programScreen.eventKeyRead(event)
	}
	if programScreen.screenSimulated {
		columns, rows = programScreen.ScreenSizeGet()
		return EventKindNone, 0, 0, 0, columns, rows
	}
	var timeoutExpiry <-chan time.Time
	if timeoutMilliseconds >= 0 {
		timer := time.NewTimer(time.Duration(timeoutMilliseconds) * time.Millisecond)
		defer timer.Stop()
		timeoutExpiry = timer.C
	}
	var stopPoll <-chan time.Time
	if programScreen.screenStopRequested != nil {
		ticker := time.NewTicker(screenStopPollInterval)
		defer ticker.Stop()
		stopPoll = ticker.C
	}
	for {
		select {
		case event, open := <-programScreen.screenOpened.EventQ():
			if !open {
				return EventKindScreenClosed, 0, 0, 0, 0, 0
			}
			switch event := event.(type) {
			case *tcell.EventKey:
				if event.Pressed() {
					return programScreen.eventKeyRead(event)
				}
			case *tcell.EventResize:
				width, height := event.Size()
				return EventKindResize, 0, 0, 0, int32(width), int32(height)
			}
		case <-stopPoll:
			if programScreen.screenStopRequested.Load() {
				return EventKindScreenClosed, 0, 0, 0, 0, 0
			}
		case <-timeoutExpiry:
			columns, rows = programScreen.ScreenSizeGet()
			return EventKindNone, 0, 0, 0, columns, rows
		}
	}
}

func (programScreen *ProgramScreen) eventKeyRead(event *tcell.EventKey) (int32, int32, int32, int32, int32, int32) {
	character := int32(0)
	if event.Key() == tcell.KeyRune {
		for _, first := range event.Str() {
			character = first
			break
		}
	}
	columns, rows := programScreen.ScreenSizeGet()
	return EventKindKey, int32(event.Key()), character, int32(event.Modifiers()), columns, rows
}

func styleOf(foreground int32, background int32, attributes int32) tcell.Style {
	style := tcell.StyleDefault.Foreground(colorOf(foreground)).Background(colorOf(background))
	style = style.Bold(attributes&AttributeBold != 0).Dim(attributes&AttributeDim != 0).Italic(attributes&AttributeItalic != 0)
	style = style.Blink(attributes&AttributeBlink != 0).Reverse(attributes&AttributeReverse != 0).StrikeThrough(attributes&AttributeStrikeThrough != 0)
	if attributes&AttributeUnderline != 0 {
		style = style.Underline(true)
	}
	return style
}

func colorOf(code int32) color.Color {
	switch {
	case code >= 0 && code <= 0xFFFFFF:
		return color.NewHexColor(code)
	case code >= ColorPaletteFirst && code <= ColorPaletteLast:
		return color.PaletteColor(int(code - ColorPaletteFirst))
	}
	return color.Default
}

func colorCodeOf(screenColor color.Color) int32 {
	switch {
	case !screenColor.Valid():
		return ColorDefault
	case screenColor.IsRGB():
		return screenColor.Hex()
	}
	return ColorPaletteFirst + int32(screenColor&0xFF)
}

func attributesOf(style tcell.Style) int32 {
	attributes := int32(0)
	for _, attribute := range [...]struct {
		attributeSet  bool
		attributeCode int32
	}{
		{style.HasBold(), AttributeBold}, {style.HasDim(), AttributeDim}, {style.HasItalic(), AttributeItalic},
		{style.HasUnderline(), AttributeUnderline}, {style.HasBlink(), AttributeBlink}, {style.HasReverse(), AttributeReverse},
		{style.HasStrikeThrough(), AttributeStrikeThrough},
	} {
		if attribute.attributeSet {
			attributes |= attribute.attributeCode
		}
	}
	return attributes
}
