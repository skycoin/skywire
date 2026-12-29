package sandbox

import (
	"bytes"
)

// Path is a path a running CX program passes to a file opcode, validated to
// stay inside the sandbox root, see #414 and #433. It views the cleaned bytes
// that PathClean appended, which the calling library keeps in its pool (D139).
type Path struct {
	pathText    []byte
	pathFileLog *FileLog
}

// Text returns the cleaned, slash separated path. The caller must not write
// to it.
func (programPath Path) Text() []byte {
	return programPath.pathText
}

// PathFromBytes validates a path read from program memory and returns it
// cleaned in new bytes.
func PathFromBytes(pathBytes []byte) (Path, *FileError) {
	return PathClean(nil, pathBytes)
}

// PathClean validates a path read from program memory and appends it cleaned
// to dst, returning a Path that views the appended bytes. It must be
// relative, use only '/' and not start with ".." once cleaned.
func PathClean(dst []byte, pathBytes []byte) (Path, *FileError) {
	return PathCleanLogged(dst, pathBytes, nil)
}

// PathCleanLogged is PathClean for a program with the file log fileLog, which
// gets a refused path and every operation on the Path it returns.
func PathCleanLogged(dst []byte, pathBytes []byte, fileLog *FileLog) (Path, *FileError) {
	switch {
	case len(pathBytes) == 0:
		return pathReject(fileLog, FileErrorCodePathInvalid, FilePathReasonEmpty, pathBytes)
	case len(pathBytes) > PathLengthMaximum:
		return pathReject(fileLog, FileErrorCodePathInvalid, FilePathReasonTooLong, pathBytes)
	case bytes.IndexByte(pathBytes, 0) >= 0:
		return pathReject(fileLog, FileErrorCodePathInvalid, FilePathReasonNul, pathBytes)
	case pathByteOutsidePrintableAsciiIndexFind(pathBytes) >= 0:
		return pathReject(fileLog, FileErrorCodePathInvalid, FilePathReasonByteOutsidePrintableAscii, pathBytes)
	case bytes.IndexByte(pathBytes, '\\') >= 0:
		return pathReject(fileLog, FileErrorCodePathInvalid, FilePathReasonBackslash, pathBytes)
	case pathBytes[0] == '/':
		return pathReject(fileLog, FileErrorCodePathOutsideSandbox, FilePathReasonAbsolute, pathBytes)
	case len(pathBytes) >= 2 && pathBytes[1] == ':' && pathDriveLetter(pathBytes[0]):
		return pathReject(fileLog, FileErrorCodePathOutsideSandbox, FilePathReasonVolume, pathBytes)
	}
	start := len(dst)
	dst = pathCleanAppend(dst, pathBytes)
	cleaned := dst[start:len(dst):len(dst)]
	if len(cleaned) == 2 && cleaned[0] == '.' && cleaned[1] == '.' || len(cleaned) >= 3 && cleaned[0] == '.' && cleaned[1] == '.' && cleaned[2] == '/' {
		return pathReject(fileLog, FileErrorCodePathOutsideSandbox, FilePathReasonLeavesSandbox, pathBytes)
	}
	return Path{pathText: cleaned, pathFileLog: fileLog}, nil
}

// PathMove returns programPath viewing text, which holds the same bytes, as
// when the caller has interned them in its pool. Other bytes give the empty
// Path, which no file operation accepts.
func PathMove(programPath Path, text []byte) Path {
	if !bytes.Equal(programPath.pathText, text) {
		return Path{}
	}
	return Path{pathText: text, pathFileLog: programPath.pathFileLog}
}
