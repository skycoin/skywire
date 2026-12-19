package ir

// Span is the byte range [SpanStart, SpanEnd) of absolute addresses.
type Span struct {
	SpanStart uint32
	SpanEnd   uint32
}
