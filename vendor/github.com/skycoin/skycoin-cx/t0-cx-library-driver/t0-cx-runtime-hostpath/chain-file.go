package hostpath

// ChainFile is a file cx chain reads or writes: the spec, a state, the
// calls, the log, the secret key or the output of -o.
type ChainFile struct {
	parts pathBaseRelative
}

// ChainFileNew validates pathText as a host path that names a file.
func ChainFileNew(pathText string) (ChainFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return ChainFile{}, refusal
	}
	return ChainFile{parts: parts}, nil
}

// Text returns the path as given, or "" for the zero value, a flag not given.
func (chainFile ChainFile) Text() string {
	return chainFile.parts.text()
}
