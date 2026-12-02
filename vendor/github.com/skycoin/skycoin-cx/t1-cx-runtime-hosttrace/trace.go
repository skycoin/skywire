// Package hosttrace traces the host commands and the osproc runs of a run
// for a viewer. A TraceProvider wraps the provider of the run, the recorder
// seam of docs/Sandbox.md, and hands each command, its result and its time
// to a TraceSink. The host installs it only when tracing is on, so a run
// without a trace runs no code of this package (docs/Requirements.md 14).
package hosttrace

import (
	"time"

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

// TraceProgramRun is one osproc run of a traced run. Its slices are valid
// only during TraceSink.TraceProgramRunWrite.
type TraceProgramRun struct {
	TraceProgramRunStartNano    int64
	TraceProgramRunDurationNano int64
	TraceProgramRunCommand      []byte
	TraceProgramRunDirectory    []byte
	// TraceProgramRunError is the osproc.RUN code, 0 when the command ran.
	TraceProgramRunError    int32
	TraceProgramRunExitCode int32
	// TraceProgramRunOutput is the standard output, or both outputs for
	// osproc.Run, which joins them.
	TraceProgramRunOutput []byte
	TraceProgramRunStderr []byte
}

// TraceSink receives the entries of a traced run in the order they end.
type TraceSink interface {
	TraceEntryWrite(entry *TraceEntry)
	TraceProgramRunWrite(run *TraceProgramRun)
}

// traceFile is a file handle the run holds open.
type traceFile struct {
	traceFilePath        []byte
	traceFileMode        int64
	traceFileWritten     bool
	traceFileBeforeFound bool
	traceFileBefore      []byte
}

// TraceProvider runs every command on the provider it wraps and hands it
// to its sink. It reads the content of a file the run creates before the
// open and after the close, two more commands on the wrapped provider, so
// it wraps a provider that runs commands, never a replay provider.
type TraceProvider struct {
	traceProviderInner hostcommand.Provider
	traceProviderSink  TraceSink
	traceProviderFiles map[int64]*traceFile
	traceProviderEntry TraceEntry
}

// TraceProviderMake returns a provider that runs commands on inner and
// traces them to sink.
func TraceProviderMake(inner hostcommand.Provider, sink TraceSink) *TraceProvider {
	return &TraceProvider{traceProviderInner: inner, traceProviderSink: sink, traceProviderFiles: map[int64]*traceFile{}}
}

// ProviderName is the name of the wrapped provider, since a trace does not
// change what a command does.
func (provider *TraceProvider) ProviderName() string {
	return provider.traceProviderInner.ProviderName()
}

// ProviderCommandClass is the class of the wrapped provider.
func (provider *TraceProvider) ProviderCommandClass(kind hostcommand.CommandKind) hostcommand.CommandClass {
	return provider.traceProviderInner.ProviderCommandClass(kind)
}

// ProviderCommandRun runs command on the wrapped provider and traces it.
func (provider *TraceProvider) ProviderCommandRun(command *hostcommand.Command, result *hostcommand.CommandResult) {
	creating := command.CommandKind == hostcommand.CommandKindFileOpen && command.CommandIntegers[0] != hostcommand.CommandFileOpenModeRead
	var before []byte
	beforeFound := false
	if creating {
		before, beforeFound = provider.contentRead(command.CommandBytes)
	}
	start := time.Now()
	provider.traceProviderInner.ProviderCommandRun(command, result)
	duration := time.Since(start)

	entry := &provider.traceProviderEntry
	*entry = TraceEntry{TraceEntryStartNano: start.UnixNano(), TraceEntryDurationNano: int64(duration), TraceEntryCommand: command, TraceEntryResult: result}
	switch command.CommandKind {
	case hostcommand.CommandKindFileOpen:
		entry.TraceEntryPath = command.CommandBytes
		if result.CommandResultCode == 0 {
			provider.traceProviderFiles[result.CommandResultResource] = &traceFile{
				traceFilePath:        append([]byte(nil), command.CommandBytes...),
				traceFileMode:        command.CommandIntegers[0],
				traceFileWritten:     command.CommandIntegers[0] == hostcommand.CommandFileOpenModeCreate,
				traceFileBeforeFound: beforeFound,
				traceFileBefore:      before,
			}
		}
	case hostcommand.CommandKindFileRead, hostcommand.CommandKindFileWrite, hostcommand.CommandKindFileSeek, hostcommand.CommandKindFileSync:
		if len(command.CommandBytes) > 0 && command.CommandKind == hostcommand.CommandKindFileRead {
			entry.TraceEntryPath = command.CommandBytes
			break
		}
		if file := provider.traceProviderFiles[command.CommandResource]; file != nil {
			entry.TraceEntryPath = file.traceFilePath
			if command.CommandKind == hostcommand.CommandKindFileWrite {
				file.traceFileWritten = true
			}
		}
	case hostcommand.CommandKindFileClose:
		file := provider.traceProviderFiles[command.CommandResource]
		if file == nil {
			break
		}
		delete(provider.traceProviderFiles, command.CommandResource)
		entry.TraceEntryPath = file.traceFilePath
		if file.traceFileWritten {
			// The read after the close may reuse the buffers of result, which
			// a close leaves empty.
			after, _ := provider.contentRead(file.traceFilePath)
			entry.TraceEntryWritten = true
			entry.TraceEntryContentBeforeFound = file.traceFileBeforeFound
			entry.TraceEntryContentBefore = file.traceFileBefore
			entry.TraceEntryContentAfter = after
		}
	case hostcommand.CommandKindFileRemove, hostcommand.CommandKindDirectoryTreeCreate, hostcommand.CommandKindDirectoryTreeRemove, hostcommand.CommandKindDirectoryEntriesRead:
		entry.TraceEntryPath = command.CommandBytes
	}
	provider.traceProviderSink.TraceEntryWrite(entry)
}

// contentRead reads the whole file at path on the wrapped provider and
// returns a copy, and false when it cannot be read.
func (provider *TraceProvider) contentRead(path []byte) ([]byte, bool) {
	command := hostcommand.CommandFileReadWholeMake(path)
	var result hostcommand.CommandResult
	provider.traceProviderInner.ProviderCommandRun(&command, &result)
	if result.CommandResultCode != 0 {
		return nil, false
	}
	return append([]byte{}, result.CommandResultBytes...), true
}
