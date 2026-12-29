//go:build !nocxos && (!cxcore || cxcorelibraryfile)

// VIOLATION HOST-083: H, the program holds the open files and the file log. It moves to cx-host.

package ast

import (
	"fmt"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-filetable"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	fileprovider "github.com/skycoin/skycoin-cx/t2-cx-core-fileprovider"
)

// ProgramFileState is the open files and the file log of one program run.
type ProgramFileState = fileprovider.ProgramFileState

// ProgramFileGet returns the open file of fileIndex, a handle of prgrm, nil
// for one that is not open.
func (prgrm *CXProgram) ProgramFileGet(fileIndex int32) filetable.File {
	return prgrm.ProgramFiles.ProgramFileStateTable.FileGet(fileIndex)
}

// ProgramFileLogOf returns the file log of prgrm, off until
// ProgramFileLogEnable.
func (prgrm *CXProgram) ProgramFileLogOf() *sandbox.FileLog {
	return &prgrm.ProgramFiles.ProgramFileStateLog
}

// ProgramFileLogEnable turns the file log of prgrm on or off, by os.LogFile
// or cx --debug-file-access. It goes to the standard output of prgrm.
func (prgrm *CXProgram) ProgramFileLogEnable(enable bool) {
	prgrm.ProgramFiles.ProgramFileStateLog = sandbox.FileLog{}
	if enable {
		prgrm.ProgramFiles.ProgramFileStateLog.FileLogWriter = prgrm.ProgramStdoutWriterOf()
	}
}

// ProgramFilesClose ends the file library of prgrm after its run: it stops
// the CPU profiles prgrm left running and closes the files it left open.
func (prgrm *CXProgram) ProgramFilesClose() {
	if err := prgrm.ProgramOsLibrary.OsLibraryProfileMng.OsProfilesStop(); err != nil {
		fmt.Fprintln(prgrm.ProgramStderrWriterOf(), err)
	}
	prgrm.ProgramFiles.ProgramFileStateTable.FileTableClose()
}

// programFileProviderPrepare points the provider of prgrm at its file system,
// open files and file log.
func (prgrm *CXProgram) programFileProviderPrepare() {
	prgrm.programFileProvider.FileSystemProviderFileSystem = prgrm.ProgramFileSystem
	prgrm.programFileProvider.FileSystemProviderFiles = &prgrm.ProgramFiles
}
