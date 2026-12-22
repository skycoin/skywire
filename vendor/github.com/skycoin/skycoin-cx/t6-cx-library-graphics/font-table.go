//go:build cxfx

package graphics

func cxfxFontGet(fontIndex int32) *Font {
	if uint32(fontIndex) >= FontCountMax || cxfxState.CxfxFontTable[fontIndex] == nil {
		cxfxTableIndexAssertFailure(CxfxTableKindFont, fontIndex)
	}
	return cxfxState.CxfxFontTable[fontIndex]
}

func cxfxFontAdd(font *Font) int32 {
	for fontIndex := range cxfxState.CxfxFontTable {
		if cxfxState.CxfxFontTable[fontIndex] == nil {
			cxfxState.CxfxFontTable[fontIndex] = font
			return int32(fontIndex)
		}
	}
	cxfxTableFullAssertFailure(CxfxTableKindFont, FontCountMax)
	return -1
}
