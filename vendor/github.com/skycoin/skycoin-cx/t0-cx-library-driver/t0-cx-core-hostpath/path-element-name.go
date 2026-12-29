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
