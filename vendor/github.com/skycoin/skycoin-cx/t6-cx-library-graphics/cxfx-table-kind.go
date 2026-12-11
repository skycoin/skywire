//go:build cxfx

package graphics

// CxfxTableKind names the table an i32 index of a cxfx program points
// into, the value its CX functions call a handle, for the assert text.
type CxfxTableKind int32

const (
	CxfxTableKindWindow CxfxTableKind = iota
	CxfxTableKindFont
	CxfxTableKindTexturePixels
	CxfxTableKindGif
	CxfxTableKindCallbackI32I32
)
