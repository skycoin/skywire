package programrun

import (
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
)

// The trailer ends a file that cx build made: the core binary, the serialized
// program, then TrailerSizeBytes bytes. The layout is in "Built programs" in
// docs/IR.md. All integers are little endian.
const (
	TrailerSizeBytes     = 32
	TrailerMagic         = "CXBUNDLE"
	TrailerFormatVersion = 1
)

func coreTrailerContentInvalid(path TrailerFilePathText, problem TrailerProblemText) *sandbox.FileError {
	return &sandbox.FileError{
		FileErrorCode:      sandbox.FileErrorCodeContentInvalid,
		FileErrorOperation: sandbox.FileOperationRead,
		FileErrorText:      sandbox.FileErrorReportText(problem),
		FileErrorPath:      sandbox.FileErrorPathText(path),
	}
}
