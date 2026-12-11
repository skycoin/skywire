package hosttrace

import (
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
)

// TraceEntry is one host command of a traced run. Its slices are valid
// only during TraceSink.TraceEntryWrite.
type TraceEntry struct {
	TraceEntryStartNano    int64
	TraceEntryDurationNano int64
	TraceEntryCommand      *hostcommand.Command
	TraceEntryResult       *hostcommand.CommandResult
	// TraceEntryPath is the program path of the command, or of the file a
	// command on an open file handle was opened with.
	TraceEntryPath []byte
	// TraceEntryWritten is set on the FileClose of a file the run created
	// or wrote. TraceEntryContentBefore then holds the content the file had
	// before it was opened, TraceEntryContentAfter the content at close,
	// and TraceEntryContentBeforeFound says whether it existed before.
	TraceEntryWritten            bool
	TraceEntryContentBeforeFound bool
	TraceEntryContentBefore      []byte
	TraceEntryContentAfter       []byte
}
