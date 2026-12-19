package ast

// CXFunctionEscape says where a function may keep the address an input holds.
type CXFunctionEscape uint8

const (
	// CXFunctionEscapeNone keeps it only for the call.
	CXFunctionEscapeNone CXFunctionEscape = iota
	// CXFunctionEscapeResult may return it in an output.
	CXFunctionEscapeResult
	// CXFunctionEscapeHeap may keep it after the call.
	CXFunctionEscapeHeap
)
