package parsing

// compileTimeIfValue is a value of a compile-time condition. Integers of
// every type are compared by value, as untyped constants of Go are.
type compileTimeIfValue struct {
	valueKind         compileTimeIfKind
	valueTruth        bool
	valueInteger      int64
	valueUnquotedText string
}
