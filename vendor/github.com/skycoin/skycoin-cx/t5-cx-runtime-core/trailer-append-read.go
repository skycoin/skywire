package core

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"

	sandbox "github.com/skycoin/skycoin-cx/t1-cx-runtime-sandbox"
)

// The trailer ends a file that cx build made: the core binary, the serialized
// program, then TrailerSizeBytes bytes. The layout is in "Built programs" in
// docs/IR.md. All integers are little endian.
const (
	TrailerSizeBytes     = 32
	TrailerMagic         = "CXBUNDLE"
	TrailerFormatVersion = 1
)

// TrailerProblemText says why a trailer does not fit the file it ends.
type TrailerProblemText string

// TrailerFilePathText is the host path of a file that may end in a trailer,
// a core binary or a program cx build made.
type TrailerFilePathText string

// Trailer describes the program a trailer marks.
type Trailer struct {
	TrailerOffset           uint64 // offset of the program from the start of the file
	TrailerProgramSizeBytes uint64 // length of the program in bytes
	TrailerChecksum         uint32 // CRC-32 (IEEE) of the program
}

// TrailerAppend returns core followed by program and its trailer.
func TrailerAppend(core []byte, program []byte) []byte {
	out := make([]byte, 0, len(core)+len(program)+TrailerSizeBytes)
	out = append(out, core...)
	out = append(out, program...)
	out = binary.LittleEndian.AppendUint64(out, uint64(len(core)))
	out = binary.LittleEndian.AppendUint64(out, uint64(len(program)))
	out = binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(program))
	out = binary.LittleEndian.AppendUint32(out, TrailerFormatVersion)
	return append(out, TrailerMagic...)
}

// TrailerDecode reads the trailer from tail, the last TrailerSizeBytes
// bytes of a file of fileSizeBytes bytes. found is false when tail is no
// trailer. problem is not empty when it is one that does not fit the file.
func TrailerDecode(tail []byte, fileSizeBytes uint64) (trailer Trailer, found bool, problem TrailerProblemText) {
	if len(tail) != TrailerSizeBytes || !bytes.Equal(tail[24:], []byte(TrailerMagic)) {
		return trailer, false, ""
	}
	trailer.TrailerOffset = binary.LittleEndian.Uint64(tail[0:])
	trailer.TrailerProgramSizeBytes = binary.LittleEndian.Uint64(tail[8:])
	trailer.TrailerChecksum = binary.LittleEndian.Uint32(tail[16:])
	if version := binary.LittleEndian.Uint32(tail[20:]); version != TrailerFormatVersion {
		return trailer, true, TrailerProblemText(fmt.Sprintf("trailer format %d, this core reads format %d", version, TrailerFormatVersion))
	}
	end := trailer.TrailerOffset + trailer.TrailerProgramSizeBytes
	if end < trailer.TrailerOffset || end+TrailerSizeBytes != fileSizeBytes {
		return trailer, true, TrailerProblemText(fmt.Sprintf("trailer gives a program of %d bytes at %d, which does not end at the trailer of a %d byte file", trailer.TrailerProgramSizeBytes, trailer.TrailerOffset, fileSizeBytes))
	}
	return trailer, true, ""
}

// TrailerRead returns the program appended to the file at path, nil
// when the file ends in no trailer.
func TrailerRead(path TrailerFilePathText) ([]byte, *sandbox.FileError) {
	// os and the file errors take the path as Go text.
	hostPath := string(path)
	file, err := os.Open(hostPath)
	if err != nil {
		return nil, sandbox.FileErrorWrap(sandbox.FileOperationOpen, hostPath, err)
	}
	defer file.Close()
	fileStat, err := file.Stat()
	if err != nil {
		return nil, sandbox.FileErrorWrap(sandbox.FileOperationRead, hostPath, err)
	}
	fileSizeBytes := fileStat.Size()
	if fileSizeBytes < TrailerSizeBytes {
		return nil, nil
	}
	tail := make([]byte, TrailerSizeBytes)
	if _, err := file.ReadAt(tail, fileSizeBytes-TrailerSizeBytes); err != nil {
		return nil, sandbox.FileErrorWrap(sandbox.FileOperationRead, hostPath, err)
	}
	trailer, found, problem := TrailerDecode(tail, uint64(fileSizeBytes))
	if !found {
		return nil, nil
	}
	if problem != "" {
		return nil, coreTrailerContentInvalid(path, problem)
	}
	program := make([]byte, trailer.TrailerProgramSizeBytes)
	if _, err := file.ReadAt(program, int64(trailer.TrailerOffset)); err != nil && err != io.EOF {
		return nil, sandbox.FileErrorWrap(sandbox.FileOperationRead, hostPath, err)
	}
	if crc32.ChecksumIEEE(program) != trailer.TrailerChecksum {
		return nil, coreTrailerContentInvalid(path, "the appended program does not match its checksum")
	}
	return program, nil
}

func coreTrailerContentInvalid(path TrailerFilePathText, problem TrailerProblemText) *sandbox.FileError {
	return &sandbox.FileError{
		FileErrorCode:      sandbox.FileErrorCodeContentInvalid,
		FileErrorOperation: sandbox.FileOperationRead,
		FileErrorText:      sandbox.FileErrorReportText(problem),
		FileErrorPath:      sandbox.FileErrorPathText(path),
	}
}
