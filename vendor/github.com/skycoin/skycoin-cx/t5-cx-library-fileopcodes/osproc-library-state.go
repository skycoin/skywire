//go:build !nocxos

package fileopcodes

// The osproc system library, sys/osproc, runs commands and reads the
// environment, which a program may only do when the run enables osproc
// (decisions D119 and D170). It shares this package with the file library.
// The call pool, the command words and the trace sink of a run are fields
// of its CXProgram, so two programs run osproc at the same time.

import "sync"

// osprocCommandRunSlots are the commands osproc.RunStart started, each
// named by a handle of its index and generation. The processes belong to
// the process, so every program shares the slots, and
// osprocCommandRunSlotsLock guards which slot is taken by which handle.
// VIOLATION: state outside State. Owner: t5-cx-library-fileopcodes; one table of processes per process, D139 on #412.
var (
	osprocCommandRunSlots     = commandRunSlotsMake()
	osprocCommandRunSlotsLock sync.Mutex
)
