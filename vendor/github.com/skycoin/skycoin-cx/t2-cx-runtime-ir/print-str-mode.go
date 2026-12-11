package ir

// PrintStrMode is how OpcodePrintStr writes a str.
type PrintStrMode uint32

const (
	// PrintStrModeRaw writes the bytes as they are, printf %s and %v.
	PrintStrModeRaw PrintStrMode = iota
	// PrintStrModeLine writes the bytes and a new line, string.PrintLine.
	PrintStrModeLine
)
