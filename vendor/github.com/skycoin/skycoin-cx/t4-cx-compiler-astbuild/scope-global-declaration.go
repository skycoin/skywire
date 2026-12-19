package astbuild

// scopeGlobalDeclaration is a global a function declared, the name as
// written with its position, and whether the body used it.
type scopeGlobalDeclaration struct {
	key        SymbolTableKey
	globalName ScopeGlobalName
	used       bool
}
