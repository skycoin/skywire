package hosttrace

// traceFile is a file handle the run holds open.
type traceFile struct {
	traceFilePath        []byte
	traceFileMode        int64
	traceFileWritten     bool
	traceFileBeforeFound bool
	traceFileBefore      []byte
}
