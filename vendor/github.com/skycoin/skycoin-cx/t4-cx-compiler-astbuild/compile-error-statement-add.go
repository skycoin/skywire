package astbuild

import (
	"bytes"

	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// StripNameNumber returns name without the n: prefix SymbolsTableUpdate gives
// a local variable.
func StripNameNumber(prgrm *ast.CXProgram, localName stringpool.StringGid) stringpool.StringGid {
	text := prgrm.CXProgramNameBytes(localName)
	index := bytes.IndexByte(text, ':')
	if index == -1 {
		return localName
	}

	return prgrm.CxIrState.StringPool.StringPoolIntern(text[index+1:])
}

// CompileErrorStatementAdd records a compile error at the line the compiler is
// at, for source it cannot build the AST of. These places used to panic. An
// error already recorded on the line is the cause, so no second one is added.
func CompileErrorStatementAdd(prgrm *ast.CXProgram, reason ast.CompileErrorDescriptionText) {
	records := prgrm.CxIrState.CompileErrorList.CompileErrorListRecords
	if last := len(records) - 1; last >= 0 && records[last].CompileErrorRecordFile == CurrentFile && records[last].CompileErrorRecordLine == LineNo && !ast.CompileErrorCodeWarning(records[last].CompileErrorRecordCode) {
		prgrm.CxIrState.CompileErrorList.CompileErrorListFailed = true
		return
	}
	prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeText, CurrentFile, LineNo, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, "cannot compile this statement: "+reason)})
}

// CompileErrorStatementFailureAdd is CompileErrorStatementAdd with the text
// of failure as the reason.
func CompileErrorStatementFailureAdd(prgrm *ast.CXProgram, failure error) {
	CompileErrorStatementAdd(prgrm, ast.CompileErrorDescriptionText(failure.Error()))
}
