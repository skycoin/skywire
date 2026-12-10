package ast

import stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"

// CXNameText is the text of a name a CX program declares or refers to, a
// package, function, struct, field or variable, as the string pool holds it.
type CXNameText string

// CXSourceFilePathText is the path of a CX source file, as the command line
// or the package loader gives it to the compiler.
type CXSourceFilePathText string

// CXSourceLineText is the source text of the line a CX statement is on, which
// a line expression keeps for the -ast output.
type CXSourceLineText string

// CXProgramSourceLineIntern interns the source text of a line in the string
// pool of the program. It is called while compiling only.
func (prgrm *CXProgram) CXProgramSourceLineIntern(text CXSourceLineText) stringpool.StringGid {
	return prgrm.CxIrState.StringPool.StringPoolIntern([]byte(text))
}

// CXProgramNameIntern interns a name in the string pool of the program, see
// #413. It is called while compiling only.
func (prgrm *CXProgram) CXProgramNameIntern(text CXNameText) stringpool.StringGid {
	return prgrm.CxIrState.StringPool.StringPoolIntern([]byte(text))
}

// CXProgramNameFind returns the Gid of a name without interning it, and false
// when no name has that text. It works on a frozen pool, for run time lookups.
func (prgrm *CXProgram) CXProgramNameFind(text CXNameText) (stringpool.StringGid, bool) {
	return prgrm.CxIrState.StringPool.StringPoolFind([]byte(text))
}

// CXProgramNameFindBytes is CXProgramNameFind for a name read from program
// memory, so the caller needs no Go string.
func (prgrm *CXProgram) CXProgramNameFindBytes(text []byte) (stringpool.StringGid, bool) {
	return prgrm.CxIrState.StringPool.StringPoolFind(text)
}

// CXProgramNameBytes returns the bytes of a name. Only boundary code calls it,
// diagnostics, printing, the serializer and the REPL. The caller must not
// write to them.
func (prgrm *CXProgram) CXProgramNameBytes(gid stringpool.StringGid) []byte {
	return prgrm.CxIrState.StringPool.StringPoolBytes(gid)
}

// CXProgramNameText returns a name as text that views the pool, for boundary
// code. It does not allocate.
// VIOLATION STRHOT-284: B, name text for compiler code run by an opcode, #412.
func (prgrm *CXProgram) CXProgramNameText(gid stringpool.StringGid) CXNameText {
	return CXNameText(prgrm.CxIrState.StringPool.StringPoolText(gid))
}

// CXProgramMethodNameIntern interns "receiverName.methodName", the function
// name of a method. It is called while compiling only.
func (prgrm *CXProgram) CXProgramMethodNameIntern(receiverName stringpool.StringGid, methodName stringpool.StringGid) stringpool.StringGid {
	receiver := prgrm.CXProgramNameBytes(receiverName)
	method := prgrm.CXProgramNameBytes(methodName)
	methodFunctionName := make([]byte, 0, len(receiver)+1+len(method))
	methodFunctionName = append(methodFunctionName, receiver...)
	methodFunctionName = append(methodFunctionName, '.')
	methodFunctionName = append(methodFunctionName, method...)
	return prgrm.CxIrState.StringPool.StringPoolIntern(methodFunctionName)
}

// CXProgramSourceFileIntern returns the Gid of the source file at path,
// registering it on first use. It is called while compiling only.
func (prgrm *CXProgram) CXProgramSourceFileIntern(path CXSourceFilePathText) SourceFileGid {
	return prgrm.CxIrState.SourceFileMng.SourceFileIntern(prgrm.CxIrState.StringPool.StringPoolIntern([]byte(path)))
}

// CXProgramSourceFileText returns the path of a source file as text that
// views the pool, for diagnostics, printing and the serializer.
// VIOLATION STRHOT-285: E, error or assert text, built on a failure branch only, #412.
func (prgrm *CXProgram) CXProgramSourceFileText(gid SourceFileGid) CXSourceFilePathText {
	return CXSourceFilePathText(prgrm.CxIrState.StringPool.StringPoolText(prgrm.CxIrState.SourceFileMng.SourceFilePath(gid)))
}

// CXProgramSourceFileBytes returns the path of a source file viewed from the
// string pool, for printing. The caller must not write to it.
func (prgrm *CXProgram) CXProgramSourceFileBytes(gid SourceFileGid) []byte {
	return prgrm.CxIrState.StringPool.StringPoolBytes(prgrm.CxIrState.SourceFileMng.SourceFilePath(gid))
}
