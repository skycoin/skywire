package ast

// CXProgramLookupErrorCode names the program table or the lookup that
// failed, see the code ranges of docs/ErrorHandling.md.
type CXProgramLookupErrorCode uint32

const (
	CXProgramLookupErrorCodePackageIndex CXProgramLookupErrorCode = 8001 + iota
	CXProgramLookupErrorCodeStructIndex
	CXProgramLookupErrorCodeLineIndex
	CXProgramLookupErrorCodeArgumentIndex
	CXProgramLookupErrorCodeAtomicOperatorIndex
	CXProgramLookupErrorCodeTypeSignatureIndex
	CXProgramLookupErrorCodeTypeSignatureArrayIndex
	CXProgramLookupErrorCodeTypeSignatureStructIndex
	CXProgramLookupErrorCodeOperationTypeMissing
	CXProgramLookupErrorCodeLineMissing
)
