package hostpath

// PathFile is a host path that names a file, for a host that reads or
// writes a file its user names and has no type of its own for it.
type PathFile struct {
	parts pathBaseRelative
}

// PathFileNew validates pathText as a host path that names a file.
func PathFileNew(pathText string) (PathFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return PathFile{}, refusal
	}
	return PathFile{parts: parts}, nil
}

// Text returns the path as given, or "" for the zero value, a flag not given.
func (pathFile PathFile) Text() string {
	return pathFile.parts.text()
}
