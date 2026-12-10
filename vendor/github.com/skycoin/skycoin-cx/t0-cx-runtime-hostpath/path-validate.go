// Package hostpath holds the paths of the host file system that cx and the
// tools read and write, each in a type whose constructor validates it, see
// #414 and docs/HostPaths.md. Program paths are sandbox.Path in
// t1-cx-runtime-sandbox.
package hostpath

import (
	"path/filepath"
	"strings"
)

// PathLengthMaximum is the longest relative part of a host path accepted, in
// bytes. Synth set "Path lengths max of 255 characters" on 2026-12-08, #414,
// and the part below the project or system directory on 2026-12-09.
const PathLengthMaximum = 255

// A relative part holds only printable ASCII, the bytes from space to tilde,
// as Synth set "Unicode banned in path names" on 2026-12-08, #414.
const (
	pathByteAsciiPrintableFirstCode = 0x20
	pathByteAsciiPrintableLastCode  = 0x7e
)

// pathBaseRelative is a host path as the base it is below and the part
// relative to that base. The path is the base text followed by relativeText,
// byte for byte as it was given. The zero value is no path.
type pathBaseRelative struct {
	baseGid      BaseGid
	relativeText string
}

// text returns the whole path, for the os and filepath calls.
func (parts pathBaseRelative) text() string {
	if parts.baseGid == BaseGidWorkingDirectory {
		return parts.relativeText
	}
	return baseTextOf(parts.baseGid) + parts.relativeText
}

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

// pathFileSplit splits pathText at its base. A relative pathText is below
// the working directory and all of it is checked. An absolute one below a
// project base is split there. Any other absolute one is a system path, whose
// directory becomes a system base and whose last element is checked.
func pathFileSplit(pathText string) (pathBaseRelative, *PathRefusal) {
	return pathSplit(pathText, 0)
}

// pathDirectorySplit is pathFileSplit for a directory, which becomes a base
// of directoryKind itself when it is outside every project base.
func pathDirectorySplit(pathText string, directoryKind BaseKind) (pathBaseRelative, *PathRefusal) {
	return pathSplit(pathText, directoryKind)
}

func pathSplit(pathText string, directoryKind BaseKind) (pathBaseRelative, *PathRefusal) {
	switch {
	case pathText == "":
		return pathBaseRelative{}, &PathRefusal{PathRefusalCode: PathRefusalCodeEmpty}
	case strings.IndexByte(pathText, 0) >= 0:
		return pathBaseRelative{}, &PathRefusal{PathRefusalCode: PathRefusalCodeNul, pathText: pathText}
	}
	baseWorkingDirectoryRegister()
	if !filepath.IsAbs(pathText) {
		return pathBaseRelative{relativeText: pathText}, pathRelativeCheck(pathText, 0)
	}
	if gid, found := baseProjectFind(pathText); found {
		baseByteCount := len(baseTextOf(gid))
		return pathBaseRelative{baseGid: gid, relativeText: pathText[baseByteCount:]}, pathRelativeCheck(pathText, baseByteCount)
	}
	if directoryKind != 0 {
		return pathBaseRelative{baseGid: baseRegister(pathText, directoryKind)}, nil
	}
	baseByteCount := pathSystemDirectoryLength(pathText)
	if refusal := pathRelativeCheck(pathText, baseByteCount); refusal != nil {
		return pathBaseRelative{}, refusal
	}
	return pathBaseRelative{baseGid: baseRegister(pathText[:baseByteCount], BaseKindSystem), relativeText: pathText[baseByteCount:]}, nil
}

// pathSystemDirectoryLength returns the length of the directory of the
// absolute pathText, with its separator when the directory is a root.
func pathSystemDirectoryLength(pathText string) int {
	separatorIndex := strings.LastIndexAny(pathText, pathSeparators)
	if separatorIndex <= len(filepath.VolumeName(pathText)) {
		return separatorIndex + 1
	}
	return separatorIndex
}

// pathRelativeCheck checks the part of pathText after its base of baseByteCount
// bytes. The separator that follows the base is not counted.
func pathRelativeCheck(pathText string, baseByteCount int) *PathRefusal {
	relativeText := pathText[baseByteCount:]
	if baseByteCount > 0 && relativeText != "" && strings.ContainsRune(pathSeparators, rune(relativeText[0])) {
		relativeText = relativeText[1:]
	}
	if len(relativeText) > PathLengthMaximum {
		return &PathRefusal{PathRefusalCode: PathRefusalCodeTooLong, pathText: pathText, baseText: pathText[:baseByteCount], relativeByteCount: len(relativeText)}
	}
	if index := pathByteOutsidePrintableAsciiIndexFind(pathText[baseByteCount:]); index >= 0 {
		return &PathRefusal{PathRefusalCode: PathRefusalCodeByteOutsidePrintableAscii, pathText: pathText, byteOffset: baseByteCount + index}
	}
	return nil
}

// pathTextCheck checks pathText as a relative part of its own, for a name
// that is joined below a base.
func pathTextCheck(pathText string) *PathRefusal {
	switch {
	case pathText == "":
		return &PathRefusal{PathRefusalCode: PathRefusalCodeEmpty}
	case strings.IndexByte(pathText, 0) >= 0:
		return &PathRefusal{PathRefusalCode: PathRefusalCodeNul, pathText: pathText}
	}
	return pathRelativeCheck(pathText, 0)
}

// pathByteOutsidePrintableAsciiIndexFind returns the offset of the first
// byte of pathText that is not printable ASCII, or -1.
func pathByteOutsidePrintableAsciiIndexFind(pathText string) int {
	for index := 0; index < len(pathText); index++ {
		if pathText[index] < pathByteAsciiPrintableFirstCode || pathText[index] > pathByteAsciiPrintableLastCode {
			return index
		}
	}
	return -1
}

// filePathSplit is pathFileSplit for a path that names a file, which does
// not end in a separator or in a . or .. element.
func filePathSplit(pathText string) (pathBaseRelative, *PathRefusal) {
	parts, refusal := pathFileSplit(pathText)
	if refusal != nil {
		return pathBaseRelative{}, refusal
	}
	lastElement := pathText[strings.LastIndexAny(pathText, pathSeparators)+1:]
	if lastElement == "" || lastElement == "." || lastElement == ".." {
		return pathBaseRelative{}, &PathRefusal{PathRefusalCode: PathRefusalCodeDirectory, pathText: pathText}
	}
	return parts, nil
}

// pathSeparators are the separators filepath accepts on this system.
const pathSeparators = "/" + string(filepath.Separator)
