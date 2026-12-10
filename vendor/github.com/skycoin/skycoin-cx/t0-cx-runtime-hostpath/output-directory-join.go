package hostpath

import (
	"path/filepath"
	"strings"
)

// PathElementName is one name of a path, read from stored data and written
// to disk. It is not ".", "..", absolute or a volume, and holds no separator,
// so stored data cannot write outside the directory it is joined to.
type PathElementName struct {
	elementText string
}

// PathElementNameNew validates elementText as one path element.
func PathElementNameNew(elementText string) (PathElementName, error) {
	if elementText == "" {
		return PathElementName{}, &PathRefusal{PathRefusalCode: PathRefusalCodeElementUnsafe, pathText: elementText}
	}
	if refusal := pathTextCheck(elementText); refusal != nil {
		return PathElementName{}, refusal
	}
	if elementText == "." || elementText == ".." || filepath.Base(elementText) != elementText || filepath.IsAbs(elementText) || filepath.VolumeName(elementText) != "" || strings.ContainsAny(elementText, `/\`) {
		return PathElementName{}, &PathRefusal{PathRefusalCode: PathRefusalCodeElementUnsafe, pathText: elementText}
	}
	return PathElementName{elementText: elementText}, nil
}

// Text returns the element as given.
func (element PathElementName) Text() string {
	return element.elementText
}

// OutputDirectory is a directory a tool writes a tree of files into. It is
// joined only with a PathElementName. The zero value is no directory.
type OutputDirectory struct {
	parts pathBaseRelative
}

// OutputDirectoryNew validates directoryText as a host path. An absolute
// directory outside every project base is a system base of its own.
func OutputDirectoryNew(directoryText string) (OutputDirectory, error) {
	parts, refusal := pathDirectorySplit(directoryText, BaseKindSystem)
	if refusal != nil {
		return OutputDirectory{}, refusal
	}
	return OutputDirectory{parts: parts}, nil
}

// Text returns the directory as given.
func (directory OutputDirectory) Text() string {
	return directory.parts.text()
}

// SourceDirectoryJoin returns the src directory below directory.
func (directory OutputDirectory) SourceDirectoryJoin() (OutputDirectory, error) {
	return directory.childDirectoryJoin(sourceDirectoryElementText)
}

// ChildDirectoryJoin returns the directory element below directory.
func (directory OutputDirectory) ChildDirectoryJoin(element PathElementName) (OutputDirectory, error) {
	return directory.childDirectoryJoin(element.elementText)
}

func (directory OutputDirectory) childDirectoryJoin(elementText string) (OutputDirectory, error) {
	parts, refusal := directory.parts.childJoin(elementText)
	if refusal != nil {
		return OutputDirectory{}, refusal
	}
	return OutputDirectory{parts: parts}, nil
}

// ChildFileJoin returns the file element in directory.
func (directory OutputDirectory) ChildFileJoin(element PathElementName) (Path, error) {
	parts, refusal := directory.parts.childJoin(element.elementText)
	if refusal != nil {
		return Path{}, refusal
	}
	return Path{parts: parts}, nil
}
