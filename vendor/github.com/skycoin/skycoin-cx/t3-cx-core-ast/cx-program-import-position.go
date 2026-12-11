package ast

import stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"

// CXProgramImportPosition is the file, line and column of an import
// declaration. A column of 0 is unknown.
type CXProgramImportPosition struct {
	ImportFile   SourceFileGid
	ImportLine   int
	ImportColumn int
}

// CXProgramImportPositionAdd records the first position at which package pkg
// imports package name.
func (prgrm *CXProgram) CXProgramImportPositionAdd(pkg stringpool.StringGid, importedPackage stringpool.StringGid, position CXProgramImportPosition) {
	key := CXProgramImportKey{ImportPackage: pkg, ImportName: importedPackage}
	if _, found := prgrm.ImportPositions[key]; found {
		return
	}
	if prgrm.ImportPositions == nil {
		prgrm.ImportPositions = make(map[CXProgramImportKey]CXProgramImportPosition)
	}
	prgrm.ImportPositions[key] = position
}
