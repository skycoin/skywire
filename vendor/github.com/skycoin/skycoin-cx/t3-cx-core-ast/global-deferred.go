package ast

// GlobalDeferred is a global of var g = value whose value is not a literal.
// Pass one records it, and its type is the type of the value once the types
// of the functions and of the other globals are known, as in Go
// (https://go.dev/ref/spec#Variable_declarations).
type GlobalDeferred struct {
	// GlobalDeferredDeclarator is the name, which declares the global later.
	GlobalDeferredDeclarator CXArgumentIndex
	GlobalDeferredPackage    CXPackageIndex
	GlobalDeferredFile       SourceFileGid
	// The value starts at the start position and ends before the end position.
	GlobalDeferredStartLine   int
	GlobalDeferredStartColumn int
	GlobalDeferredEndLine     int
	GlobalDeferredEndColumn   int
	// A value of var a, b = f() has GlobalDeferredResults results, of which
	// the global takes the one at GlobalDeferredResult. Other values have 0.
	GlobalDeferredResult  int
	GlobalDeferredResults int
}
