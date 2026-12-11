package compileropcodes

import (
	reflecttable "github.com/skycoin/skycoin-cx/t2-cx-library-reflecttable"
	// GCREACH: t3-cx-core-ast owns the heap. The library holds the programs
	// the Go compiler builds, which allocate while it parses (D152).
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// astSlot is one parsed program. astTypeMap and astFunctionMap get the
// number in the type table of the run of each record of astTypes when a
// struct or function is first read.
type astSlot struct {
	astUsed          bool
	astGeneration    uint32
	astProgram       *ast.CXProgram
	astErrorCount    int32
	astPackages      []astPackage
	astTypes         []byte
	astTypeMap       []int32
	astFunctionMap   []int32
	astTypesAppended bool
	astTypesFit      bool
}

// astTypesAppend adds the types of an AST to table at its first struct or
// function read, and reports whether they are there. A table without the
// room keeps none, and every read of the AST returns 0.
func (slot *astSlot) astTypesAppend(table []byte) bool {
	if !slot.astTypesAppended {
		slot.astTypesAppended = true
		slot.astTypesFit = slot.astTypes != nil && reflecttable.TableAppend(table, slot.astTypes, slot.astTypeMap, slot.astFunctionMap)
	}
	return slot.astTypesFit
}
