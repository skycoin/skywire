package lower

// place is where the value of an operand is. A static place is an offset,
// relative to the frame when placeFrame is set. A computed place is the
// address held in the scratch slot placeOffset, plus placeConstant.
type place struct {
	placeOffset    uint32
	placeFrame     bool
	placeComputed  bool
	placeConstant  uint32
	placeSizeBytes uint32
}

// placeAdd adds a field offset to p.
func placeAdd(p *place, offset uint32) {
	if p.placeComputed {
		p.placeConstant += offset
	} else {
		p.placeOffset += offset
	}
}
