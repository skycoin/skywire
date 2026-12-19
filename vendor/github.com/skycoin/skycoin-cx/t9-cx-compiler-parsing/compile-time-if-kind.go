package parsing

// compileTimeIfKind is the type of a value a compile-time condition computes.
type compileTimeIfKind int

const (
	compileTimeIfKindBool compileTimeIfKind = iota
	compileTimeIfKindInteger
	compileTimeIfKindStr
)
