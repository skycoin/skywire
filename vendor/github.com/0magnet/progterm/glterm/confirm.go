//go:build unix || js

package glterm

import (
	"image"
	"image/color"
)

// CloseConfirm is a close asked for while a program still runs in what it
// would close: Tab, or the window when Tab is nil.
type CloseConfirm struct {
	Tab *Shown
}

// Lines is the question the dialog asks.
func (c *CloseConfirm) Lines() []string {
	what := "tab"
	if c.Tab == nil {
		what = "window"
	}
	return []string{"A program is still running in this " + what + ".", "Close it?"}
}

// ConfirmLayout is where the dialog and its buttons go, in the terminal's
// area.
type ConfirmLayout struct {
	Box, Close, Cancel image.Rectangle
}

// The buttons' labels.
const (
	confirmCloseLabel  = " Close "
	confirmCancelLabel = " Cancel "
)

// LayoutConfirm centers the dialog for c in an area of size, in cells of g.
func LayoutConfirm(c *CloseConfirm, g *Grid, size image.Point) ConfirmLayout {
	lines := c.Lines()
	cols := 0
	for _, l := range lines {
		cols = max(cols, len([]rune(l)))
	}
	cols += 4
	rows := len(lines) + 4 // a row above and below the text, one for the buttons and one under them
	w, h := min(cols*g.CellW, size.X), min(rows*g.CellH, size.Y)
	at := image.Pt((size.X-w)/2, (size.Y-h)/2)
	box := image.Rectangle{Min: at, Max: at.Add(image.Pt(w, h))}
	btnY := box.Max.Y - 2*g.CellH
	cancelW, closeW := len(confirmCancelLabel)*g.CellW, len(confirmCloseLabel)*g.CellW
	cancel := image.Rect(box.Max.X-2*g.CellW-cancelW, btnY, box.Max.X-2*g.CellW, btnY+g.CellH)
	closeR := image.Rect(cancel.Min.X-g.CellW-closeW, btnY, cancel.Min.X-g.CellW, btnY+g.CellH)
	return ConfirmLayout{Box: box, Close: closeR, Cancel: cancel}
}

// The dialog's colors.
var (
	confirmBG     = color.RGBA{0x2e, 0x2e, 0x2e, 0xff}
	confirmBorder = color.RGBA{0x90, 0x90, 0x90, 0xff}
	confirmFG     = color.RGBA{0xe0, 0xe0, 0xe0, 0xff}
	confirmButton = color.RGBA{0x46, 0x46, 0x46, 0xff}
)

// DrawConfirm paints the dialog for c over the terminal in dst.
func DrawConfirm(dst *image.RGBA, g *Grid, c *CloseConfirm, l ConfirmLayout) {
	g.Label(dst, l.Box, "", confirmFG, confirmBorder)
	inner := l.Box.Inset(max(1, g.CellW/8))
	g.Label(dst, inner, "", confirmFG, confirmBG)
	for i, line := range c.Lines() {
		y := l.Box.Min.Y + (i+1)*g.CellH
		g.Label(dst, image.Rect(l.Box.Min.X+2*g.CellW, y, inner.Max.X, y+g.CellH), line, confirmFG, confirmBG)
	}
	g.Label(dst, l.Close, confirmCloseLabel, confirmFG, closeRed)
	g.Label(dst, l.Cancel, confirmCancelLabel, confirmFG, confirmButton)
}

// ConfirmKey answers the waiting close by key: Enter or y closes, Escape or n
// cancels, and other keys are ignored. It reports whether the window is to
// close.
func (ts *Tabs) ConfirmKey(e KeyEvent) (windowClose bool) {
	switch {
	case e.Key == KeyEnter, e.Key == KeyNone && e.Rune|0x20 == 'y':
		return ts.ConfirmAnswer(true)
	case e.Key == KeyEscape, e.Key == KeyNone && e.Rune|0x20 == 'n':
		return ts.ConfirmAnswer(false)
	}
	return false
}

// ConfirmPress answers the waiting close by a press at p on the dialog's
// buttons, in the terminal area of size, and reports whether the window is to
// close. A press elsewhere is ignored.
func (ts *Tabs) ConfirmPress(g *Grid, size, p image.Point) (windowClose bool) {
	if ts.Confirm == nil {
		return false
	}
	l := LayoutConfirm(ts.Confirm, g, size)
	switch {
	case p.In(l.Close):
		return ts.ConfirmAnswer(true)
	case p.In(l.Cancel):
		return ts.ConfirmAnswer(false)
	}
	return false
}
