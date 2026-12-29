//go:build nocxos || (cxcore && !cxcorelibraryfile)

// VIOLATION HOST-084: H, the program holds the open files and the file log. It moves to cx-host.

package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-filetable"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
)

// ProgramFileState is empty in a build without the file library.
type ProgramFileState = struct{}

// ProgramFileGet returns no file in a build without the file library.
func (prgrm *CXProgram) ProgramFileGet(fileIndex int32) filetable.File { return nil }

// ProgramFileLogOf returns no file log in a build without the file library.
func (prgrm *CXProgram) ProgramFileLogOf() *sandbox.FileLog { return nil }

// ProgramFileLogEnable does nothing in a build without the file library.
func (prgrm *CXProgram) ProgramFileLogEnable(enable bool) {}

// ProgramFilesClose does nothing in a build without the file library.
func (prgrm *CXProgram) ProgramFilesClose() {}

// programFileProviderPrepare points the provider of prgrm at its file system.
func (prgrm *CXProgram) programFileProviderPrepare() {
	prgrm.programFileProvider.FileSystemProviderFileSystem = prgrm.ProgramFileSystem
}
