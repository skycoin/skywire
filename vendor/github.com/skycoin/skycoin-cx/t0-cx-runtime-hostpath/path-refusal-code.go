package hostpath

import "fmt"

// PathRefusalCode is the rule a host path broke.
type PathRefusalCode int

// The rules of the constructors of this package.
const (
	PathRefusalCodeEmpty PathRefusalCode = iota + 1
	PathRefusalCodeTooLong
	PathRefusalCodeNul
	PathRefusalCodeDirectory
	PathRefusalCodeElementUnsafe
	PathRefusalCodeByteOutsidePrintableAscii
)

// PathRefusal is the error of a constructor of this package.
type PathRefusal struct {
	PathRefusalCode PathRefusalCode
	pathText        string
	// baseText and relativeByteCount describe a relative part that is too
	// long, and byteOffset is the offset in pathText of a refused byte.
	baseText          string
	relativeByteCount int
	byteOffset        int
}

func (refusal *PathRefusal) Error() string {
	switch refusal.PathRefusalCode {
	case PathRefusalCodeEmpty:
		return "empty path"
	case PathRefusalCodeTooLong:
		if refusal.baseText == "" {
			return fmt.Sprintf("path of %d bytes is longer than %d", len(refusal.pathText), PathLengthMaximum)
		}
		return fmt.Sprintf("path %q is %d bytes below %q, longer than %d", refusal.pathText, refusal.relativeByteCount, refusal.baseText, PathLengthMaximum)
	case PathRefusalCodeNul:
		return fmt.Sprintf("path %q holds a NUL byte", refusal.pathText)
	case PathRefusalCodeDirectory:
		return fmt.Sprintf("path %q names a directory, not a file", refusal.pathText)
	case PathRefusalCodeByteOutsidePrintableAscii:
		return fmt.Sprintf("path %q holds byte 0x%02x at offset %d, a path below the project, working or system directory holds only printable ASCII, 0x%02x to 0x%02x", refusal.pathText, refusal.pathText[refusal.byteOffset], refusal.byteOffset, pathByteAsciiPrintableFirstCode, pathByteAsciiPrintableLastCode)
	case PathRefusalCodeElementUnsafe:
		return fmt.Sprintf("unsafe name %q", refusal.pathText)
	}
	return fmt.Sprintf("path %q refused with code %d", refusal.pathText, refusal.PathRefusalCode)
}
