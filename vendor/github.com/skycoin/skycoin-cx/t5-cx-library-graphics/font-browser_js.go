//go:build cxfx

package graphics

// Font is a font of sys/gltext in the browser. LoadTrueType rasterizes its
// glyphs with golang/freetype into an atlas texture laid out as gltext lays
// it out on the desktop, so the metrics and glyph rectangles are the same.
type Font struct {
	FontGlyphs         []FontGlyph
	FontLowRune        rune
	FontDirection      int32
	FontTexture        uint32
	FontAtlasWidth     int
	FontAtlasHeight    int
	FontGlyphWidthMax  int
	FontGlyphHeightMax int
}
