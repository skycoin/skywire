package ast

import (
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// CompileErrorList holds the compile errors of a program in the order they
// were found. CompileErrorListPrinted counts the records already printed.
// The token fields hold the position of the token the parser read last.
type CompileErrorList struct {
	CompileErrorListRecords     []CompileErrorRecord
	CompileErrorListPrinted     int
	CompileErrorListTokenFile   SourceFileGid
	CompileErrorListTokenLine   int
	CompileErrorListTokenColumn int
	// CompileErrorListPreliminary counts the records of the preliminary stage,
	// which the body pass does not record again.
	CompileErrorListPreliminary int
	// CompileErrorListImportsFailed names the packages whose import failed,
	// whose members report no error of their own.
	CompileErrorListImportsFailed []stringpool.StringGid
	// CompileErrorListFailed records that an error which is not a warning was
	// added, so the compile fails.
	CompileErrorListFailed bool
}

// CompileErrorListInit sets up an empty list with room for capacity records.
func (list *CompileErrorList) CompileErrorListInit(capacity int) {
	list.CompileErrorListRecords = make([]CompileErrorRecord, 0, capacity)
	list.CompileErrorListPrinted = 0
	list.CompileErrorListTokenFile, list.CompileErrorListTokenLine, list.CompileErrorListTokenColumn = SourceFileGidNil, 0, 0
	list.CompileErrorListPreliminary = 0
	list.CompileErrorListImportsFailed = nil
}

// CXProgramCompileErrorTokenSet records the position of the token the
// parser is at, the column of the errors and debug records made on its line.
func (prgrm *CXProgram) CXProgramCompileErrorTokenSet(file SourceFileGid, line int, column int) {
	if prgrm == nil {
		// A lexer test runs without a program.
		return
	}
	list := &prgrm.CxIrState.CompileErrorList
	list.CompileErrorListTokenFile, list.CompileErrorListTokenLine, list.CompileErrorListTokenColumn = file, line, column
}

// CXProgramCompileErrorColumn returns the column of the token the parser is
// at when it is on line of file, and 0 otherwise.
func (prgrm *CXProgram) CXProgramCompileErrorColumn(file SourceFileGid, line int) int {
	list := &prgrm.CxIrState.CompileErrorList
	if list.CompileErrorListTokenFile != file || list.CompileErrorListTokenLine != line {
		return 0
	}
	return list.CompileErrorListTokenColumn
}

// CXProgramCompileErrorAdd records a compile error at file and line, at the
// column of the token the parser is at when it is on that line.
func (prgrm *CXProgram) CXProgramCompileErrorAdd(code CompileErrorCode, file SourceFileGid, line int, operands CompileErrorOperands) {
	prgrm.CXProgramCompileErrorAddPosition(code, file, line, prgrm.CXProgramCompileErrorColumn(file, line), operands)
}

// CXProgramCompileErrorAddPosition records a compile error at file, line and
// column, and records that the program has a compile error.
func (prgrm *CXProgram) CXProgramCompileErrorAddPosition(code CompileErrorCode, file SourceFileGid, line int, column int, operands CompileErrorOperands) {
	if !CompileErrorCodeWarning(code) {
		prgrm.CxIrState.CompileErrorList.CompileErrorListFailed = true
	}
	list := &prgrm.CxIrState.CompileErrorList
	for index := range list.CompileErrorListRecords[:list.CompileErrorListPreliminary] {
		record := &list.CompileErrorListRecords[index]
		if record.CompileErrorRecordCode == code && record.CompileErrorRecordFile == file && record.CompileErrorRecordLine == line && record.CompileErrorRecordOperands == operands {
			return
		}
	}
	list.CompileErrorListRecords = append(list.CompileErrorListRecords, CompileErrorRecord{
		CompileErrorRecordCode:     code,
		CompileErrorRecordFile:     file,
		CompileErrorRecordLine:     line,
		CompileErrorRecordColumn:   column,
		CompileErrorRecordOperands: operands,
	})
}

// CompileErrorOperandIntern interns text for a StringGid operand. Only the
// error path calls it, for names that are not in the pool already. It takes
// each text type as it is, a type name, a built-in name or a CX name.
func CompileErrorOperandIntern[OperandText ~string](prgrm *CXProgram, text OperandText) int64 {
	return int64(prgrm.CxIrState.StringPool.StringPoolIntern([]byte(text)))
}

// CXProgramCompileErrorExit prints the compile errors not printed yet and
// ends the process, for a compile error the compiler cannot go on after.
func (prgrm *CXProgram) CXProgramCompileErrorExit() {
	if prgrm.CompileErrorPrint != nil {
		prgrm.CompileErrorPrint(prgrm)
	}
	os.Exit(valuetypes.CXCompilationError)
}

// CXArgumentDebugFileGidLine returns the source file and line of the debug
// record gid, SourceFileGidNil and -1 for CXArgumentDebugGidNil.
func CXArgumentDebugFileGidLine(prgrm *CXProgram, gid CXArgumentDebugGid) (SourceFileGid, int) {
	file, line, _ := CXArgumentDebugPosition(prgrm, gid)
	return file, line
}

// CXArgumentDebugPosition returns the source file, line and column of the
// debug record gid, SourceFileGidNil, -1 and 0 for CXArgumentDebugGidNil.
func CXArgumentDebugPosition(prgrm *CXProgram, gid CXArgumentDebugGid) (SourceFileGid, int, int) {
	if gid == CXArgumentDebugGidNil {
		return SourceFileGidNil, -1, 0
	}
	details := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(gid)
	return details.FileName, details.FileLine, details.FileColumn
}

// CXProgramCompileErrorAddDebug records a compile error at the source file,
// line and column of the debug record details.
func (prgrm *CXProgram) CXProgramCompileErrorAddDebug(code CompileErrorCode, details CXArgumentDebugGid, operands CompileErrorOperands) {
	file, line, column := CXArgumentDebugPosition(prgrm, details)
	prgrm.CXProgramCompileErrorAddPosition(code, file, line, column, operands)
}

// CXProgramImportFailedAdd records that the import of the package name failed.
func (prgrm *CXProgram) CXProgramImportFailedAdd(packageName stringpool.StringGid) {
	list := &prgrm.CxIrState.CompileErrorList
	list.CompileErrorListImportsFailed = append(list.CompileErrorListImportsFailed, packageName)
}

// CXProgramImportFailed reports whether the import of the package name failed.
func (prgrm *CXProgram) CXProgramImportFailed(packageName stringpool.StringGid) bool {
	for _, failed := range prgrm.CxIrState.CompileErrorList.CompileErrorListImportsFailed {
		if failed == packageName {
			return true
		}
	}
	return false
}

// CXProgramCompileErrorAddLine records a compile error at file and line with
// no column, for a check after a function is parsed, when the token the
// parser is at is past the function.
func (prgrm *CXProgram) CXProgramCompileErrorAddLine(code CompileErrorCode, file SourceFileGid, line int, operands CompileErrorOperands) {
	prgrm.CXProgramCompileErrorAddPosition(code, file, line, 0, operands)
}

// CXProgramCompileErrorCount counts the recorded errors, without warnings.
func (prgrm *CXProgram) CXProgramCompileErrorCount() int {
	count := 0
	for _, record := range prgrm.CxIrState.CompileErrorList.CompileErrorListRecords {
		if !CompileErrorCodeWarning(record.CompileErrorRecordCode) {
			count++
		}
	}
	return count
}
