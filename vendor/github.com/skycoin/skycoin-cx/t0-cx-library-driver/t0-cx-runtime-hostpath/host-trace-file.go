package hostpath

// HostTraceFile is the file cx --trace appends the host commands of a run
// to, in the text form of t1-cx-runtime-hosttrace.
type HostTraceFile struct {
	parts pathBaseRelative
}

// HostTraceFileNew validates pathText as a host path that names a file.
func HostTraceFileNew(pathText string) (HostTraceFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return HostTraceFile{}, refusal
	}
	return HostTraceFile{parts: parts}, nil
}

// Text returns the path as given, or "" for the zero value, no trace.
func (traceFile HostTraceFile) Text() string {
	return traceFile.parts.text()
}
