package ir

// Line maps the instructions from LinePc up to the next Line of the same
// function to a source line. LineFile indexes ImageFileNames, and
// LineSourceIndex is the line in that file, counted from 1.
type Line struct {
	LinePc          uint32
	LineFile        uint32
	LineSourceIndex uint32
}

// LineAt returns the line of pc in function, false when it has none.
func LineAt(image *Image, function uint32, pc uint32) (Line, bool) {
	fn := &image.ImageFuncs[function]
	lines := image.ImageLines[fn.FuncLineFirst : fn.FuncLineFirst+fn.FuncLineCount]
	found := false
	var line Line
	for i := range lines {
		if lines[i].LinePc > pc {
			break
		}
		line = lines[i]
		found = true
	}
	return line, found
}
