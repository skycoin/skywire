// VIOLATION HOST-088: F, opens textures and sounds beside the command layer, so no record holds them.
// cx-host-abi.file_open-read replaces it.

package ast

import (
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-core-hostcommand"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-filetable"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// ProgramStringBytesRead returns the bytes of the str in value. They alias
// program memory, so the caller copies them before the program runs on.
func ProgramStringBytesRead(prgrm *CXProgram, cxValue *CXValue) []byte {
	return cxValue.StrBytesGet(prgrm)
}

// ProgramFileSystemPathRead validates the str in value as a program path and
// interns it cleaned in pool, the pool of the library that calls, see #433
// and D139 on #412. The Path views the pool bytes of the Gid.
func ProgramFileSystemPathRead(prgrm *CXProgram, cxValue *CXValue, pool *stringpool.StringPool) (sandbox.Path, stringpool.StringGid, *sandbox.FileError) {
	cleaned, fileError := sandbox.PathCleanLogged(pool.StringPoolArenaFree(), ProgramStringBytesRead(prgrm, cxValue), prgrm.ProgramFileLogOf())
	if fileError != nil {
		return sandbox.Path{}, stringpool.StringGidNil, fileError
	}
	gid := pool.StringPoolIntern(cleaned.Text())
	return sandbox.PathMove(cleaned, pool.StringPoolBytes(gid)), gid, nil
}

// ProgramHostProviderOf returns the provider the host opcodes of prgrm run
// their commands on: ProgramHostProvider when the host set one, otherwise
// the file system provider over ProgramFileSystem as it is now.
func (prgrm *CXProgram) ProgramHostProviderOf() hostcommand.Provider {
	if prgrm.ProgramHostProvider != nil {
		return prgrm.ProgramHostProvider
	}
	prgrm.programFileProviderPrepare()
	return &prgrm.programFileProvider
}

// ProgramSandboxFileOpen opens the program path in value for reading inside
// the program's sandbox root, cleaning the path into pool. Only the texture
// and sound loads of the graphics library use it, outside the host command
// layer until T55k (docs/Sandbox.md).
func ProgramSandboxFileOpen(prgrm *CXProgram, cxValue *CXValue, pool *stringpool.StringPool) (filetable.File, *sandbox.FileError) {
	programPath, _, fileError := ProgramFileSystemPathRead(prgrm, cxValue, pool)
	if fileError != nil {
		return nil, fileError
	}
	return sandbox.FileOpen(prgrm.ProgramFileSystem, programPath)
}
