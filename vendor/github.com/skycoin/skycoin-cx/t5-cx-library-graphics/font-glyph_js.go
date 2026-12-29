//go:build cxfx

package graphics

// FontGlyph is the rectangle of a glyph in the atlas of its Font, in pixels
// from the top left, and the distance to the next glyph.
type FontGlyph struct {
	GlyphLeft    int
	GlyphTop     int
	GlyphWidth   int
	GlyphHeight  int
	GlyphAdvance int
}
