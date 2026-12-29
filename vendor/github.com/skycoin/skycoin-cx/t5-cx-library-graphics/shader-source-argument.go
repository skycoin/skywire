//go:build cxfx

package graphics

// ShaderSourceArgument is the source pointer and length glShaderSource
// reads.
type ShaderSourceArgument struct {
	CxfxShaderSourcePointer   *uint8
	CxfxShaderSourceSizeBytes int32
}
