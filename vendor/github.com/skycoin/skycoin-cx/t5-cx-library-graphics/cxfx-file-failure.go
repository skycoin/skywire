//go:build cxfx

package graphics

import (
	"fmt"

	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// cxfxFileFailure is why a cxfx opcode could not load the file at a program
// path, with the format cxfxFileFailureReport builds its text from.
type cxfxFileFailure uint8

const (
	cxfxFileFailureWavOpen cxfxFileFailure = iota
	cxfxFileFailureTexturePath
	cxfxFileFailureTextureOpen
	cxfxFileFailureGifOpen
	cxfxFileFailureGifDecode
)

// cxfxFileFailureReport raises a runtime error for the file at
// pathBytes, with the text of fileError or of the Go error cause.
// STRHOT REPORTER: builds the text of a file a cxfx opcode could not load, #412.
func cxfxFileFailureReport(prgrm *ast.CXProgram, failure cxfxFileFailure, pathBytes []byte, fileError *sandbox.FileError, cause error) {
	var reason string
	if fileError != nil {
		reason = string(fileError.FileErrorTextOf(pathBytes))
	}
	var text string
	switch failure {
	case cxfxFileFailureWavOpen:
		text = reason
	case cxfxFileFailureTexturePath:
		text = fmt.Sprintf("texture %q: %s\n", pathBytes, reason)
	case cxfxFileFailureTextureOpen:
		text = fmt.Sprintf("texture %q not found on disk: %s\n", pathBytes, reason)
	case cxfxFileFailureGifOpen:
		text = fmt.Sprintf("file not found %q, %s", pathBytes, reason)
	default:
		text = fmt.Sprintf("failed to decode file %q, %v", pathBytes, cause)
	}
	ast.RuntimeFaultRaise(prgrm, text)
}
