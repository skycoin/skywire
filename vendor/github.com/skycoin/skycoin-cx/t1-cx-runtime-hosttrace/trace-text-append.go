package hosttrace

import (
	"strconv"

	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
)

// TraceTextHeader starts the text form of a trace, which cx --trace
// writes. Each line after it is one entry, its fields separated by tabs,
// with \n, \t, \r and \\ escaped as in the tapes of the CX agents:
//
//	file SEQUENCE START DURATION KIND CODE HANDLE MODE COUNT PATH [BEFORE-FOUND BEFORE AFTER]
//	proc SEQUENCE START DURATION RUN-ERROR EXIT-CODE COMMAND DIRECTORY OUTPUT STDERR
//
// START is Unix nanoseconds, DURATION nanoseconds and KIND the name of
// the command kind. HANDLE is the file resource, - for a command that names
// a path instead. MODE is the open mode of a FileOpen, 0 otherwise. COUNT
// is the bytes read or written. The last three fields of a file line are
// only on the FileClose of a written file.
const TraceTextHeader TraceHeaderText = "# cx host trace 1\n"

// TraceHeaderText is the first line of the text form of a trace.
type TraceHeaderText string

// TraceEntryTextAppend appends the text line of entry, numbered sequence,
// to buffer.
func TraceEntryTextAppend(buffer []byte, sequence uint64, entry *TraceEntry) []byte {
	command, entryResult := entry.TraceEntryCommand, entry.TraceEntryResult
	count, mode, resource, resourceNamed := int64(0), int64(0), command.CommandResource, true
	switch command.CommandKind {
	case hostcommand.CommandKindFileOpen:
		mode, resource = command.CommandIntegers[0], entryResult.CommandResultResource
	case hostcommand.CommandKindFileRead:
		count, resourceNamed = int64(len(entryResult.CommandResultBytes)), len(command.CommandBytes) == 0
	case hostcommand.CommandKindFileWrite:
		count = int64(len(command.CommandBytes))
	case hostcommand.CommandKindFileClose, hostcommand.CommandKindFileSeek, hostcommand.CommandKindFileSync:
	default:
		resourceNamed = false
	}
	buffer = append(buffer, "file\t"...)
	buffer = strconv.AppendUint(buffer, sequence, 10)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, entry.TraceEntryStartNano, 10)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, entry.TraceEntryDurationNano, 10)
	buffer = append(buffer, '\t')
	buffer = append(buffer, hostcommand.CommandKindName(command.CommandKind)...)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, int64(entryResult.CommandResultCode), 10)
	buffer = append(buffer, '\t')
	if resourceNamed {
		buffer = strconv.AppendInt(buffer, resource, 10)
	} else {
		buffer = append(buffer, '-')
	}
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, mode, 10)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, count, 10)
	buffer = append(buffer, '\t')
	buffer = TraceTextEscapeAppend(buffer, entry.TraceEntryPath)
	if entry.TraceEntryWritten {
		buffer = append(buffer, '\t')
		buffer = strconv.AppendBool(buffer, entry.TraceEntryContentBeforeFound)
		buffer = append(buffer, '\t')
		buffer = TraceTextEscapeAppend(buffer, entry.TraceEntryContentBefore)
		buffer = append(buffer, '\t')
		buffer = TraceTextEscapeAppend(buffer, entry.TraceEntryContentAfter)
	}
	return append(buffer, '\n')
}

// TraceProgramRunTextAppend appends the text line of run, numbered
// sequence, to buffer.
func TraceProgramRunTextAppend(buffer []byte, sequence uint64, run *TraceProgramRun) []byte {
	buffer = append(buffer, "proc\t"...)
	buffer = strconv.AppendUint(buffer, sequence, 10)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, run.TraceProgramRunStartNano, 10)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, run.TraceProgramRunDurationNano, 10)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, int64(run.TraceProgramRunError), 10)
	buffer = append(buffer, '\t')
	buffer = strconv.AppendInt(buffer, int64(run.TraceProgramRunExitCode), 10)
	buffer = append(buffer, '\t')
	buffer = TraceTextEscapeAppend(buffer, run.TraceProgramRunCommand)
	buffer = append(buffer, '\t')
	buffer = TraceTextEscapeAppend(buffer, run.TraceProgramRunDirectory)
	buffer = append(buffer, '\t')
	buffer = TraceTextEscapeAppend(buffer, run.TraceProgramRunOutput)
	buffer = append(buffer, '\t')
	buffer = TraceTextEscapeAppend(buffer, run.TraceProgramRunStderr)
	return append(buffer, '\n')
}

// TraceTextEscapeAppend appends text to buffer with \n, \t, \r and \\
// escaped.
func TraceTextEscapeAppend(buffer []byte, text []byte) []byte {
	for _, c := range text {
		switch c {
		case '\\':
			buffer = append(buffer, '\\', '\\')
		case '\n':
			buffer = append(buffer, '\\', 'n')
		case '\t':
			buffer = append(buffer, '\\', 't')
		case '\r':
			buffer = append(buffer, '\\', 'r')
		default:
			buffer = append(buffer, c)
		}
	}
	return buffer
}
