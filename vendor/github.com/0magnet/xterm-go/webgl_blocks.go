package xterm

import "github.com/0magnet/xterm-go/vt"

// Block elements drawn as rectangles.
//
// A half block, a quadrant or a bar is a solid shape, so it has no use for a
// glyph in the texture atlas. The atlas keys a glyph by its character and both
// colors, which for a picture drawn in half blocks with a color of its own at
// each cell is a new glyph at every cell of every frame. Each costs a
// rasterization and a pixel readback, and together they fill the page and
// start it over. Drawn as rectangles in the foreground color the same cells
// cost one rectangle each and nothing is remembered.
//
// The shades (U+2591 to U+2593) are patterns rather than solids and stay in
// the atlas.

// blockUnits is how many parts a cell is cut into. Eighths are the finest
// block element there is.
const blockUnits = 8

// blockRect is a part of a cell, in eighths of its width and height.
type blockRect struct{ x0, y0, x1, y1 uint8 }

// blockRects fills out with the parts of a cell that block element code
// colors, and returns how many it wrote. It returns 0 for any other code.
func blockRects(code uint32, out *[2]blockRect) int {
	switch {
	case code == 0x2580: // upper half
		out[0] = blockRect{0, 0, 8, 4}
		return 1
	case code >= 0x2581 && code <= 0x2588: // lower one eighth to full
		n := uint8(code - 0x2580) // #nosec G115 -- 1 to 8
		out[0] = blockRect{0, 8 - n, 8, 8}
		return 1
	case code >= 0x2589 && code <= 0x258F: // left seven eighths to one eighth
		n := uint8(0x2590 - code) // #nosec G115 -- 1 to 7
		out[0] = blockRect{0, 0, n, 8}
		return 1
	case code == 0x2590: // right half
		out[0] = blockRect{4, 0, 8, 8}
		return 1
	case code == 0x2594: // upper one eighth
		out[0] = blockRect{0, 0, 8, 1}
		return 1
	case code == 0x2595: // right one eighth
		out[0] = blockRect{7, 0, 8, 8}
		return 1
	case code >= 0x2596 && code <= 0x259F:
		return quadrantRects(quadrants[code-0x2596], out)
	}
	return 0
}

// Quadrant masks: upper left 1, upper right 2, lower left 4, lower right 8.
var quadrants = [10]uint8{4, 8, 1, 1 | 4 | 8, 1 | 8, 1 | 2 | 4, 1 | 2 | 8, 2, 2 | 4, 2 | 4 | 8}

func quadrantRects(mask uint8, out *[2]blockRect) int {
	n := 0
	for half := uint8(0); half < 2; half++ {
		left, right := mask>>(half*2)&1 != 0, mask>>(half*2)&2 != 0
		y0, y1 := half*4, half*4+4
		switch {
		case left && right:
			out[n] = blockRect{0, y0, 8, y1}
		case left:
			out[n] = blockRect{0, y0, 4, y1}
		case right:
			out[n] = blockRect{4, y0, 8, y1}
		default:
			continue
		}
		n++
	}
	return n
}

// GlyphDrawnAsRects reports whether a character is drawn as rectangles and so
// never reaches the glyph atlas.
func GlyphDrawnAsRects(code uint32) bool {
	var scratch [2]blockRect
	return blockRects(code, &scratch) > 0
}

// blockPainted reports whether a cell is drawn as rectangles. Anything that
// adds to the glyph, a line through it or a dimming, keeps it in the atlas.
func blockPainted(code, fg, bg uint32) bool {
	if code&combinedCharBitMask != 0 || !GlyphDrawnAsRects(code) {
		return false
	}
	return fg&(vt.FgUnderline|vt.FgStrikethrough|vt.FgInvisible) == 0 && bg&(vt.BgOverline|vt.BgDim) == 0
}

// blockColor is the color a block cell is painted in, as the atlas would have
// chosen it for the glyph.
func blockColor(fg, bg uint32, colors *ColorSet) uint32 {
	mode, value := fg&vt.AttrCMMask, fg&vt.AttrPColorMask
	rgb := fg & vt.AttrRGBMask
	if fg&vt.FgInverse != 0 {
		mode, value, rgb = bg&vt.AttrCMMask, bg&vt.AttrPColorMask, bg&vt.AttrRGBMask
	} else if fg&vt.FgBold != 0 && mode == vt.AttrCMP16 && value < 8 {
		value += 8
	}
	switch mode {
	case vt.AttrCMP16, vt.AttrCMP256:
		return cssToRGB(colors.Ansi[value&0xff])
	case vt.AttrCMRGB:
		return rgb
	}
	if fg&vt.FgInverse != 0 {
		return cssToRGB(colors.Background)
	}
	return cssToRGB(colors.Foreground)
}

// blockEdge is where eighth part of a cell size pixels long falls, rounded to
// a whole pixel so that neighbors meet without a gap or an overlap.
func blockEdge(size, part int) int { return (size*part + blockUnits/2) / blockUnits }

// combinedCharBitMask marks a model cell holding a combined character.
const combinedCharBitMask = 0x80000000
