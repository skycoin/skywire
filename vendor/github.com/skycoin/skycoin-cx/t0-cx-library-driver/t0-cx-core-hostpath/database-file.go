package hostpath

// DatabaseFile is the bolt file of the package store tools. The zero value
// is no file.
type DatabaseFile struct {
	parts pathBaseRelative
}

// DatabaseFileNew validates pathText as a host path that names a file.
func DatabaseFileNew(pathText string) (DatabaseFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return DatabaseFile{}, refusal
	}
	return DatabaseFile{parts: parts}, nil
}

// Text returns the path as given.
func (databaseFile DatabaseFile) Text() string {
	return databaseFile.parts.text()
}
