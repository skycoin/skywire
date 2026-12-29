//go:build !nocxos

package fileopcodes

// The osproc system library, sys/osproc, runs commands and reads the
// environment, which a program may only do when the run enables osproc
// (decisions D119 and D170). It shares this package with the file library.
// The call pool, the command words and the trace sink of a run are fields
// of its CXProgram, and its processes are in its run state, so two programs
// run osproc at the same time.

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t1-cx-library-osprocstate"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// commandRunMngOf returns the manager of the processes osproc.RunStart
// started in the run of prgrm, made at first use.
func commandRunMngOf(prgrm *ast.CXProgram) *osprocstate.CommandRunMng {
	state := &prgrm.CxRunState.CxRunStateLibraries[opcodetable.LibraryCodeOsproc]
	commandRuns, found := (*state).(*osprocstate.CommandRunMng)
	if !found {
		commandRuns = &osprocstate.CommandRunMng{}
		*state = commandRuns
	}
	return commandRuns
}
