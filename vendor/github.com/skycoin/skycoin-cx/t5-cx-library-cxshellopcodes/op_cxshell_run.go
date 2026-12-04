// Package cxshellopcodes holds the cxshell system library. It is a package
// of its own so that no cx build core, which links the file library, links
// the shell.
package cxshellopcodes

// The cxshell system library, sys/cxshell, runs a shell script inside the
// executor on the file backing of the run (decision D172). It starts no
// process and reads no host path, environment or clock, but it is a library
// like osproc, off unless the run enables it, and chain mode refuses it.

import (
	"context"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-library-cxshell"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-opcodes" // thin: only LibraryLink; registration API, keep
)

// OpCxshellRun is cxshell.Run(script str) (exitCode i32, stdout str,
// stderr str): runs script with the cxshell builtins on the file backing of
// prgrm, from its root, with no environment and the clock at 0.
// VIOLATION STRHOT-370: B, the script and the output pass to websh as Go strings, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpCxshellRun(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if prgrm.ProgramFileSystem == nil {
		outputs[0].I32Set(prgrm, cxshell.ExitCodeRefused)
		outputs[1].StrBytesSet(prgrm, nil)
		outputs[2].StrBytesSet(prgrm, []byte("cxshell: the run has no file system\n"))
		return
	}
	script := cxshell.ScriptText(inputs[0].StrBytesGet(prgrm))
	code, stdout, stderr := cxshell.RunText(context.Background(), script, cxshell.Options{OptionsFileSystem: prgrm.ProgramFileSystem})
	outputs[0].I32Set(prgrm, int32(code))
	outputs[1].StrBytesSet(prgrm, []byte(stdout))
	outputs[2].StrBytesSet(prgrm, []byte(stderr))
}

// PackageRegister links cxshell.Run, the one function of the cxshell
// library.
func PackageRegister(prgrm *ast.CXProgram) {
	opcodes.LibraryLink(opcodetable.LibraryNumberCxshell, LibraryCxshellDispatch)
}
