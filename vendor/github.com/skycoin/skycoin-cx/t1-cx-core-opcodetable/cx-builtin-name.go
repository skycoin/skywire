package opcodetable

// CXBuiltinName is the name a CX program calls a built-in by, an opcode such
// as add or a library function such as osproc.Run. Programs use it, so it is
// never renamed.
type CXBuiltinName string
