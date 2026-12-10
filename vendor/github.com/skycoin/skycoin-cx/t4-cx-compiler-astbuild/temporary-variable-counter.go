package astbuild

import (
	"strconv"

	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

var (
	// VIOLATION: state outside State. Owner: t4-cx-compiler-astbuild; moves to ParseMng in phase 2.
	TemporaryVariableCounter int
)

// temporaryVariableNameGenerate interns the name prefix_N of the next temporary
// variable in the string pool of prgrm.
func temporaryVariableNameGenerate(prgrm *ast.CXProgram, prefix ast.CXNameText) stringpool.StringGid {
	var buf [64]byte
	temporaryName := append(buf[:0], prefix...)
	temporaryName = append(temporaryName, '_')
	temporaryName = strconv.AppendInt(temporaryName, int64(TemporaryVariableCounter), 10)
	TemporaryVariableCounter++

	return prgrm.CxIrState.StringPool.StringPoolIntern(temporaryName)
}
