package floatparse

// FloatParseResult says whether FloatParseBytes parsed its input.
type FloatParseResult uint8

const (
	// FloatParseResultOK is a well formed number in range.
	FloatParseResultOK FloatParseResult = iota
	// FloatParseResultRange is a well formed number more than 1/2 ULP past
	// the largest float of the size, strconv.ErrRange. The value is ±Inf.
	FloatParseResultRange
	// FloatParseResultSyntax is malformed input, strconv.ErrSyntax. The
	// value is 0.
	FloatParseResultSyntax
)
