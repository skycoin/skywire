package valuetypes

// DecimalParseUint parses text as strconv.ParseUint(text, 10, bitCount) does,
// without a Go string, and reports false where that returns an error.
func DecimalParseUint(text []byte, bitCount uint) (uint64, bool) {
	if len(text) == 0 {
		return 0, false
	}
	maxValue := uint64(1)<<bitCount - 1
	var parsedInteger uint64
	for _, c := range text {
		if c < '0' || c > '9' {
			return 0, false
		}
		digit := uint64(c - '0')
		if parsedInteger > (maxValue-digit)/10 {
			return 0, false
		}
		parsedInteger = parsedInteger*10 + digit
	}
	return parsedInteger, true
}

// DecimalParseInt parses text as strconv.ParseInt(text, 10, bitCount) does,
// without a Go string, and reports false where that returns an error.
func DecimalParseInt(text []byte, bitCount uint) (int64, bool) {
	negative := false
	if len(text) > 0 && (text[0] == '+' || text[0] == '-') {
		negative = text[0] == '-'
		text = text[1:]
	}
	magnitude, ok := DecimalParseUint(text, 64)
	cutoff := uint64(1) << (bitCount - 1)
	if !ok || (!negative && magnitude >= cutoff) || (negative && magnitude > cutoff) {
		return 0, false
	}
	if negative {
		return -int64(magnitude), true
	}
	return int64(magnitude), true
}
