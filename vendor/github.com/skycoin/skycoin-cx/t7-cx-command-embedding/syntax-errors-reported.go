package embedding

import (
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// SyntaxErrorsReported reports whether err of parsing.SourceStringsParse left
// the declarations incomplete. After any other error *init still compiles,
// which reports the errors of the global initializers.
func SyntaxErrorsReported(prgrm *ast.CXProgram, err error) bool {
	if err == nil {
		return false
	}
	records := prgrm.CxIrState.CompileErrorList.CompileErrorListRecords
	syntax := len(records) == 0
	for _, record := range records {
		syntax = syntax || record.CompileErrorRecordCode == ast.CompileErrorCodeSyntax || record.CompileErrorRecordCode == ast.CompileErrorCodeNoPackageDefined
	}
	return syntax
}
