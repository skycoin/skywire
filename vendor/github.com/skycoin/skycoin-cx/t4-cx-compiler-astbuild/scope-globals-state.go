package astbuild

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// scopeGlobalsState holds the global statements of the function being
// parsed, from its header to the end of FunctionDeclaration, see #486.
type scopeGlobalsState struct {
	function      ast.CXFunctionGid
	active        bool
	checking      bool
	statementSeen bool
	// maskingWarning is set by //cx:masking warning on the line before the
	// function, see #487.
	maskingWarning bool
	declarations   []scopeGlobalDeclaration
	reported       map[SymbolTableKey]bool
	// errorCountBegin is the count of compile errors when the header was read.
	errorCountBegin int
}
