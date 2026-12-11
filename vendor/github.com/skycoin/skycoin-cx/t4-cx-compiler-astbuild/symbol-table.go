package astbuild

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

type SymbolTable struct {
	varCount     int
	symbols      []ast.CXTypeSignatureIndex
	symbolsIndex []map[SymbolTableKey]int
	// functionSymbols are the signatures lookupSymbol made for function names,
	// released with their arguments at the end of FunctionDeclaration.
	functionSymbols []ast.CXTypeSignatureIndex
	// escaped are the names of the locals that live in heap objects, and
	// escapedSlots the frame slots of their declarations.
	escaped      map[stringpool.StringGid]bool
	escapedSlots []escapeSlot
	// shortDeclarationNew is whether the := being declared has declared a
	// new name yet, see CXExpressionTypeShortDeclarationShared.
	shortDeclarationNew bool
	// shortDeclarationFirst is the first name of that :=, where a := that
	// declares nothing is reported.
	shortDeclarationFirst ast.CXArgumentDebugGid
	shortDeclarationOpen  bool
}
