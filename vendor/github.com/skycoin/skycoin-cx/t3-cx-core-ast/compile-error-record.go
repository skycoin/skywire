package ast

// CompileErrorRecord is a compile error as data, see #413. The compiler
// records it without building text and the printer package prints it. A
// column of 0 is unknown.
type CompileErrorRecord struct {
	CompileErrorRecordCode     CompileErrorCode
	CompileErrorRecordFile     SourceFileGid
	CompileErrorRecordLine     int
	CompileErrorRecordColumn   int
	CompileErrorRecordOperands CompileErrorOperands
}
