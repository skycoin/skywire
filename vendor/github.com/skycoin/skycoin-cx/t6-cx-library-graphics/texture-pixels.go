//go:build cxfx

package graphics

// TexturePixels is the CPU copy of a texture that gl.UploadImageToTexture
// keeps when asked, read by gl.CxTextureGetPixel. A nil pixels is a free slot.
type TexturePixels struct {
	TexturePixelsWidth  int32
	TexturePixelsHeight int32
	TexturePixelsLevel  uint32
	TexturePixelsValues []float32
}
