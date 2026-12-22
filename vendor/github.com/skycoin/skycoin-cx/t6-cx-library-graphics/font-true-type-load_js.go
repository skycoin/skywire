//go:build cxfx

package graphics

import (
	"fmt"
	"image"
	"io"

	"github.com/golang/freetype"
	"github.com/golang/freetype/truetype"
	"golang.org/x/image/math/fixed"

	gl "github.com/skycoin/skycoin-cx/t0-cx-library-webgl"
)

// The directions of gltext.Direction.
const (
	fontDirectionLeftToRight int32 = 0
	fontDirectionRightToLeft int32 = 1
	fontDirectionTopToBottom int32 = 2
)

// fontAtlasGlyphsPerRow is the glyph count of a row of the atlas, as in
// LoadTruetype of github.com/skycoin/gltext.
const fontAtlasGlyphsPerRow = 16

// cxglLinear is GL_LINEAR, the atlas filter of gltext.
const cxglLinear = 0x2601

// fontTrueTypeLoad rasterizes the glyphs low to high of a TrueType font at
// scale points into an atlas texture. The layout follows LoadTruetype of
// github.com/skycoin/gltext, so a glyph has the rectangle it has on the
// desktop, quirks included: the first glyph sits alone on the first row.
func fontTrueTypeLoad(reader io.Reader, scale int32, low, high rune, direction int32, fixedPipeline bool) (*Font, error) {
	fontBytes, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	parsedFont, err := truetype.Parse(fontBytes)
	if err != nil {
		return nil, err
	}
	if high < low {
		return nil, fmt.Errorf("gltext.LoadTrueType: rune range %d to %d is empty", low, high)
	}
	glyphCount := int(high-low) + 1
	glyphRowCount := glyphCount/fontAtlasGlyphsPerRow + 1
	bounds := parsedFont.Bounds(fixed.Int26_6(scale))
	glyphWidth := int(bounds.Max.X - bounds.Min.X)
	glyphHeight := int(bounds.Max.Y-bounds.Min.Y) + 5
	atlasWidth := fontPowerOfTwoCeiling(glyphWidth * fontAtlasGlyphsPerRow)
	atlasHeight := fontPowerOfTwoCeiling(glyphHeight * glyphRowCount)
	atlas := image.NewRGBA(image.Rect(0, 0, atlasWidth, atlasHeight))

	context := freetype.NewContext()
	context.SetDPI(72)
	context.SetFont(parsedFont)
	context.SetFontSize(float64(scale))
	context.SetClip(atlas.Bounds())
	context.SetDst(atlas)
	context.SetSrc(image.White)

	font := &Font{
		FontGlyphs:         make([]FontGlyph, glyphCount),
		FontLowRune:        low,
		FontDirection:      direction,
		FontAtlasWidth:     atlasWidth,
		FontAtlasHeight:    atlasHeight,
		FontGlyphWidthMax:  glyphWidth,
		FontGlyphHeightMax: glyphHeight,
	}
	penLeft, penTop := 0, 0
	for glyphIndex := 0; glyphIndex < glyphCount; glyphIndex++ {
		character := low + rune(glyphIndex)
		metric := parsedFont.HMetric(fixed.Int26_6(scale), parsedFont.Index(character))
		font.FontGlyphs[glyphIndex] = FontGlyph{
			GlyphLeft:    penLeft,
			GlyphTop:     penTop - glyphHeight/2,
			GlyphWidth:   glyphWidth,
			GlyphHeight:  glyphHeight,
			GlyphAdvance: int(metric.AdvanceWidth),
		}
		baseline := freetype.Pt(penLeft, penTop+int(context.PointToFixed(float64(scale))>>8))
		if _, err := context.DrawString(string(character), baseline); err != nil {
			return nil, err
		}
		if glyphIndex%fontAtlasGlyphsPerRow == 0 {
			penLeft = 0
			penTop += glyphHeight
		} else {
			penLeft += glyphWidth
		}
	}

	font.FontTexture = gl.GenTextures()
	gl.BindTexture(cxglTexture2D, font.FontTexture)
	gl.TexParameteri(cxglTexture2D, cxglTextureMinificationFilter, cxglLinear)
	gl.TexParameteri(cxglTexture2D, cxglTextureMagnificationFilter, cxglLinear)
	gl.TexImage2D(cxglTexture2D, 0, cxglRGBA, int32(atlasWidth), int32(atlasHeight), 0, cxglRGBA, cxglUnsignedByte, atlas.Pix)
	gl.BindTexture(cxglTexture2D, 0)
	return font, nil
}

// fontPowerOfTwoCeiling is the smallest power of two not below count, Pow2
// of gltext.
func fontPowerOfTwoCeiling(count int) int {
	power := 1
	for power < count {
		power <<= 1
	}
	return power
}

// fontGlyphGet returns the atlas rectangle and the advance of a glyph.
func fontGlyphGet(font *Font, glyphIndex int) (left, top, width, height, advance int) {
	glyph := font.FontGlyphs[glyphIndex]
	return glyph.GlyphLeft, glyph.GlyphTop, glyph.GlyphWidth, glyph.GlyphHeight, glyph.GlyphAdvance
}

// Low is the first rune of the font, Font.Low of gltext.
func (font *Font) Low() rune { return font.FontLowRune }

// Texture is the atlas texture, Font.Texture of gltext.
func (font *Font) Texture() uint32 { return font.FontTexture }

// GlyphBounds is the largest glyph width and height, Font.GlyphBounds of gltext.
func (font *Font) GlyphBounds() (int, int) { return font.FontGlyphWidthMax, font.FontGlyphHeightMax }

// GlyphMetrics is the advance and height of a glyph, or the width and advance
// top to bottom, Font.GlyphMetrics of gltext.
func (font *Font) GlyphMetrics(glyphIndex uint32) (int, int) {
	advance := font.FontGlyphs[glyphIndex].GlyphAdvance
	if font.FontDirection == fontDirectionTopToBottom {
		return font.FontGlyphWidthMax, advance
	}
	return advance, font.FontGlyphHeightMax
}

// Metrics is the width and height of a line of text, Font.Metrics of gltext.
func (font *Font) Metrics(text string) (int, int) {
	if len(text) == 0 {
		return 0, 0
	}
	advanceTotal := 0
	for _, character := range text {
		glyphIndex := int(character - font.FontLowRune)
		switch {
		case glyphIndex >= 0 && glyphIndex < len(font.FontGlyphs):
			advanceTotal += font.FontGlyphs[glyphIndex].GlyphAdvance
		case font.FontDirection == fontDirectionTopToBottom:
			advanceTotal += font.FontGlyphHeightMax
		default:
			advanceTotal += font.FontGlyphWidthMax
		}
	}
	if font.FontDirection == fontDirectionTopToBottom {
		return font.FontGlyphWidthMax, advanceTotal
	}
	return advanceTotal, font.FontGlyphHeightMax
}

// Printf draws a line of text with its top left at x, y pixels from the top
// left of the viewport in the current color, Font.Printf of gltext. A rune
// outside the font draws nothing and does not move the pen, as a missing
// display list does on the desktop.
func (font *Font) Printf(x, y float32, format string, arguments ...any) error {
	text := fmt.Sprintf(format, arguments...)
	atlasWidth, atlasHeight := float32(font.FontAtlasWidth), float32(font.FontAtlasHeight)
	originX := x
	if font.FontDirection == fontDirectionRightToLeft {
		originX -= float32(font.FontGlyphWidthMax)
	}
	var vertices []float32
	var penX, penY float32
	for _, character := range text {
		glyphIndex := int(character - font.FontLowRune)
		if glyphIndex < 0 || glyphIndex >= len(font.FontGlyphs) {
			continue
		}
		glyph := font.FontGlyphs[glyphIndex]
		quadWidth, quadHeight := float32(glyph.GlyphWidth), float32(glyph.GlyphHeight)
		textureLeft := float32(glyph.GlyphLeft) / atlasWidth
		textureTop := float32(glyph.GlyphTop) / atlasHeight
		textureRight := (float32(glyph.GlyphLeft) + quadWidth) / atlasWidth
		textureBottom := (float32(glyph.GlyphTop) + quadHeight) / atlasHeight
		vertices = append(vertices,
			penX, penY, textureLeft, textureBottom,
			penX+quadWidth, penY, textureRight, textureBottom,
			penX+quadWidth, penY+quadHeight, textureRight, textureTop,
			penX, penY+quadHeight, textureLeft, textureTop)
		advance := float32(glyph.GlyphAdvance)
		switch font.FontDirection {
		case fontDirectionRightToLeft:
			penX -= advance
		case fontDirectionTopToBottom:
			penY -= advance
		default:
			penX += advance
		}
	}
	gl.TextQuadsDraw(font.FontTexture, originX, y+float32(font.FontGlyphHeightMax), vertices)
	return nil
}
