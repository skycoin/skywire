//go:build !nocxos

package fileopcodes

// The osproc system library, sys/osproc, runs commands and reads the
// environment, which a program may only do when the run enables osproc
// (decisions D119 and D170). It shares this package with the file library
// and keeps its own state.

import (
	hosttrace "github.com/skycoin/skycoin-cx/t1-cx-runtime-hosttrace"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// OsprocLibraryState is the state of the osproc library, its one global, see
// D139 on #412. OsprocLibraryCallPool holds the words of the command of one
// call and is reset when the call starts. OsprocLibraryCommandRunSlots are the
// commands osproc.RunStart started, each named by a handle of its index and
// generation.
type OsprocLibraryState struct {
	OsprocLibraryCallPool        stringpool.StringPool
	OsprocLibraryCommandWords    []stringpool.StringGid
	OsprocLibraryCommandRunSlots []commandRunSlot
	// OsprocLibraryTraceSink receives each osproc.Run and
	// osproc.RunOutputSplit when the host traces the run, nil otherwise.
	OsprocLibraryTraceSink hosttrace.TraceSink
}

// OsprocLibrary is the state of the osproc library. The run loop calls the
// osproc opcodes one at a time, so the call pool serves one call at a time.
var OsprocLibrary = OsprocLibraryState{OsprocLibraryCommandRunSlots: commandRunSlotsMake()}

// OsprocLibraryCallPoolReset empties the call pool for a new call and returns
// it.
func (state *OsprocLibraryState) OsprocLibraryCallPoolReset() *stringpool.StringPool {
	state.OsprocLibraryCallPool.StringPoolReset()
	return &state.OsprocLibraryCallPool
}
