//go:build (cgo && unix) || js

package gioterm

import (
	"image"
	"image/color"
	"image/draw"
	"runtime"

	"github.com/0magnet/gio/unit"

	"github.com/0magnet/progterm/glterm"
)

// extraKey is a button of the extra keys row: a key it sends, or the sticky
// CTRL or ALT.
type extraKey struct {
	label     string
	key       glterm.KeyEvent
	ctrl, alt bool
}

// extraKeyRows are Termux's default extra keys, above the on-screen keyboard.
// See https://wiki.termux.com/wiki/Touch_Keyboard.
var extraKeyRows = [][]extraKey{
	{
		{label: "ESC", key: glterm.KeyEvent{Key: glterm.KeyEscape}},
		{label: "/", key: glterm.KeyEvent{Rune: '/'}},
		{label: "-", key: glterm.KeyEvent{Rune: '-'}},
		{label: "HOME", key: glterm.KeyEvent{Key: glterm.KeyHome}},
		{label: "↑", key: glterm.KeyEvent{Key: glterm.KeyUp}},
		{label: "END", key: glterm.KeyEvent{Key: glterm.KeyEnd}},
		{label: "PGUP", key: glterm.KeyEvent{Key: glterm.KeyPageUp}},
	},
	{
		{label: "TAB", key: glterm.KeyEvent{Key: glterm.KeyTab}},
		{label: "CTRL", ctrl: true},
		{label: "ALT", alt: true},
		{label: "←", key: glterm.KeyEvent{Key: glterm.KeyLeft}},
		{label: "↓", key: glterm.KeyEvent{Key: glterm.KeyDown}},
		{label: "→", key: glterm.KeyEvent{Key: glterm.KeyRight}},
		{label: "PGDN", key: glterm.KeyEvent{Key: glterm.KeyPageDown}},
	},
}

const (
	// extraKeyRowDp is the height of a row of extra keys.
	extraKeyRowDp = 38
	// extraKeyLabelSp is the size of the labels on the extra keys.
	extraKeyLabelSp = 13
	// softKeyboardMinDp is the least bottom inset that is an on-screen
	// keyboard rather than the navigation bar, which is at most 48 dp.
	softKeyboardMinDp = 120
)

// extraKeysShown is whether the extra keys row is up: on Android, while the
// on-screen keyboard is.
func extraKeysShown(insetBottom unit.Dp, m *phoneModifiers) bool {
	return runtime.GOOS == "android" && insetBottom >= softKeyboardMinDp && !m.extraKeysHidden
}

// extraKeysArea is where the extra keys row is in the window, empty when it is not up.
type extraKeysArea struct {
	top  int
	size image.Point
}

// extraKeyAt is the extra key at p in a row area of size, if there is one.
func extraKeyAt(size, p image.Point) (extraKey, bool) {
	if p.X < 0 || p.Y < 0 || p.X >= size.X || p.Y >= size.Y {
		return extraKey{}, false
	}
	row := extraKeyRows[p.Y*len(extraKeyRows)/size.Y]
	return row[p.X*len(row)/size.X], true
}

// The extra keys' colors: a sticky key that is on is lit.
var (
	extraKeysBG   = color.RGBA{0x1c, 0x1c, 0x1c, 0xff}
	extraKeysFG   = color.RGBA{0xe0, 0xe0, 0xe0, 0xff}
	extraKeyLitBG = color.RGBA{0x3a, 0x6e, 0xa5, 0xff}
)

// drawExtraKeys paints the extra keys into dst, labels centered in g's font.
func drawExtraKeys(dst *image.RGBA, g *glterm.Grid, m *phoneModifiers) {
	b := dst.Bounds()
	draw.Draw(dst, b, &image.Uniform{extraKeysBG}, image.Point{}, draw.Src)
	for i, row := range extraKeyRows {
		y0, y1 := b.Dy()*i/len(extraKeyRows), b.Dy()*(i+1)/len(extraKeyRows)
		for j, k := range row {
			x0, x1 := b.Dx()*j/len(row), b.Dx()*(j+1)/len(row)
			bg := extraKeysBG
			if (k.ctrl && m.ctrl) || (k.alt && m.alt) {
				bg = extraKeyLitBG
				draw.Draw(dst, image.Rect(x0+1, y0+1, x1-1, y1-1), &image.Uniform{bg}, image.Point{}, draw.Src)
			}
			w := len([]rune(k.label)) * g.CellW
			x, y := x0+max(0, (x1-x0-w)/2), y0+max(0, (y1-y0-g.CellH)/2)
			g.Label(dst, image.Rect(x, y, min(x+w, x1), min(y+g.CellH, y1)), k.label, extraKeysFG, bg)
		}
	}
}
