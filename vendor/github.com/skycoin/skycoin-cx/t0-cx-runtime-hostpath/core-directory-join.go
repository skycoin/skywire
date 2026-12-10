package hostpath

import "path/filepath"

// CoreDirectory is a directory that holds cx build cores by their file name,
// such as the directory corearchivewrite packs. The zero value is no
// directory.
type CoreDirectory struct {
	parts pathBaseRelative
}

// CoreDirectoryNew validates directoryText as a host path. An absolute
// directory outside every project base is a system base of its own.
func CoreDirectoryNew(directoryText string) (CoreDirectory, error) {
	parts, refusal := pathDirectorySplit(directoryText, BaseKindSystem)
	if refusal != nil {
		return CoreDirectory{}, refusal
	}
	return CoreDirectory{parts: parts}, nil
}

// Text returns the directory as given.
func (directory CoreDirectory) Text() string {
	return directory.parts.text()
}

// CoreFileJoin returns the core coreFileNameText in directory.
func (directory CoreDirectory) CoreFileJoin(coreFileNameText string) (Path, error) {
	parts, refusal := directory.parts.childJoin(coreFileNameText)
	if refusal != nil {
		return Path{}, refusal
	}
	return Path{parts: parts}, nil
}

// CoreDirectory returns the path as a core directory, which has the same
// rules, for a --core that names a directory.
func (path Path) CoreDirectory() CoreDirectory {
	return CoreDirectory(path)
}

// childJoin returns elementText below parts as filepath.Join gives it, on
// the base of parts when the joined path is still below that base.
func (parts pathBaseRelative) childJoin(elementText string) (pathBaseRelative, *PathRefusal) {
	joinedText := filepath.Join(parts.text(), elementText)
	if parts.baseGid != BaseGidWorkingDirectory {
		baseText := baseTextOf(parts.baseGid)
		if baseHolds(baseText, joinedText) {
			return pathBaseRelative{baseGid: parts.baseGid, relativeText: joinedText[len(baseText):]}, pathRelativeCheck(joinedText, len(baseText))
		}
	}
	return pathFileSplit(joinedText)
}
