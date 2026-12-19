package hostpath

// Path is a host path that is not empty and whose part below its base holds
// only printable ASCII and is at most PathLengthMaximum bytes. The zero value
// is no path.
type Path struct {
	parts pathBaseRelative
}

// PathNew validates pathText as a host path.
func PathNew(pathText string) (Path, error) {
	parts, refusal := pathFileSplit(pathText)
	if refusal != nil {
		return Path{}, refusal
	}
	return Path{parts: parts}, nil
}

// Text returns the path as given, for the os and filepath calls.
func (path Path) Text() string {
	return path.parts.text()
}
