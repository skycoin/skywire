//go:build cxfx && !js

// VIOLATION HOST-128: G, draws text with a library that calls OpenGL. It needs the new command
// cx-host-abi.graphics-immediate.

package graphics

import (
	"io"

	"github.com/skycoin/gltext"
)

// Font is a font that gltext.LoadTrueType loaded, by its handle in
// State.CxfxFontTable.
type Font = gltext.Font

// fontTrueTypeLoad rasterizes the glyphs low to high of a TrueType font at
// scale points into the atlas texture of gltext.
func fontTrueTypeLoad(reader io.Reader, scale int32, low, high rune, direction int32, fixedPipeline bool) (*Font, error) {
	return gltext.LoadTruetype(reader, scale, low, high, gltext.Direction(direction), fixedPipeline)
}

// fontGlyphGet returns the atlas rectangle and the advance of a glyph.
func fontGlyphGet(font *Font, glyphIndex int) (left, top, width, height, advance int) {
	glyph := font.Glyphs()[glyphIndex]
	return glyph.X, glyph.Y, glyph.Width, glyph.Height, glyph.Advance
}
