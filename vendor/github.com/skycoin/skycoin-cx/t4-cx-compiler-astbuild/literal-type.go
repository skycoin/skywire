package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// LiteralType is the type of an array or slice literal. Lengths are
// outermost first and 0 for a slice dimension, as in CXArgument.Lengths.
type LiteralType struct {
	Lengths    []valuetypes.Pointer
	Slice      bool
	TypeCode   valuetypes.Code
	StructName ast.CXNameText
	// StructPackage is the import a struct of another package is named by, or "".
	StructPackage ast.CXNameText
	// Line and Column are where the literal starts, where a missing struct
	// is reported, or 0 for the token the parser is at.
	Line   int
	Column int
}

// LiteralTypeSlices makes elem the element type of count slice dimensions,
// as [][] before *T gives [][]*T.
func LiteralTypeSlices(elem *ast.CXArgument, count int) *ast.CXArgument {
	for i := 0; i < count; i++ {
		elem = DeclarationSpecifiers(elem, []valuetypes.Pointer{0}, opcodetable.DeclarationSlice)
	}
	return elem
}
