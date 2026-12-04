// Package hostcommand is the command layer of the CX execution environment,
// docs/Sandbox.md section 2. It holds the command kinds, the fixed shape
// Command and CommandResult with their byte encoding, and the Provider
// interface that runs commands. The record of a run is in hostrecord.
package hostcommand

import "strconv"

// CommandKind numbers a command. Numbers follow the rules of opcode
// numbers: fixed for life, never reused, stored in records.
type CommandKind uint16

// Command kinds, numbered by group in blocks of 100, docs/Sandbox.md
// section 2. A new kind takes the next free number of its group.
const (
	CommandKindFileOpen             CommandKind = 101
	CommandKindFileClose            CommandKind = 102
	CommandKindFileRead             CommandKind = 103
	CommandKindFileWrite            CommandKind = 104
	CommandKindFileSeek             CommandKind = 105
	CommandKindFileSync             CommandKind = 106
	CommandKindFileRemove           CommandKind = 107
	CommandKindDirectoryTreeCreate  CommandKind = 108
	CommandKindDirectoryTreeRemove  CommandKind = 109
	CommandKindDirectoryEntriesRead CommandKind = 110
	CommandKindWorkingDirectoryRead CommandKind = 111

	CommandKindNetUpdate         CommandKind = 201
	CommandKindNetTCPListen      CommandKind = 202
	CommandKindNetTCPDial        CommandKind = 203
	CommandKindNetUDPListen      CommandKind = 204
	CommandKindNetUDPDial        CommandKind = 205
	CommandKindNetWrite          CommandKind = 206
	CommandKindNetUDPWriteTo     CommandKind = 207
	CommandKindNetClose          CommandKind = 208
	CommandKindNetTimeoutSet     CommandKind = 209
	CommandKindNetUDPPeerResolve CommandKind = 210

	CommandKindProgramStart      CommandKind = 301
	CommandKindProgramStatus     CommandKind = 302
	CommandKindProgramKill       CommandKind = 303
	CommandKindProgramWait       CommandKind = 304
	CommandKindProgramOutputRead CommandKind = 305

	CommandKindShellRun CommandKind = 401

	CommandKindTerminalArgumentRead  CommandKind = 501
	CommandKindTerminalInputLineRead CommandKind = 502
	CommandKindTerminalOutputWrite   CommandKind = 503
	CommandKindTerminalSizeGet       CommandKind = 504
	CommandKindTerminalRawSet        CommandKind = 505
	CommandKindTerminalKeyRead       CommandKind = 506
	CommandKindTerminalControlWrite  CommandKind = 507

	CommandKindGraphicsWindowOpen   CommandKind = 601
	CommandKindGraphicsWindowClose  CommandKind = 602
	CommandKindGraphicsFrameBegin   CommandKind = 603
	CommandKindGraphicsDraw         CommandKind = 604
	CommandKindGraphicsFramePresent CommandKind = 605

	CommandKindInputPoll CommandKind = 701

	CommandKindClockNow   CommandKind = 801
	CommandKindClockSleep CommandKind = 802

	CommandKindRandomSeedRead CommandKind = 901

	CommandKindEnvironmentVariableRead CommandKind = 1001
)

// CommandClass says how a command's result is recorded, docs/Sandbox.md
// section 4. The numbers are stored in records.
type CommandClass uint8

const (
	// CommandClassPure is a result that follows from earlier commands of
	// the run. The record holds only its hash.
	CommandClassPure CommandClass = 1
	// CommandClassHostState is a result that follows from host state at the
	// start of the run. The record holds the result.
	CommandClassHostState CommandClass = 2
	// CommandClassExternal is a result that comes from outside the run. The
	// record holds the result.
	CommandClassExternal CommandClass = 3
	// CommandClassOutput has no result the program reads. The record holds
	// only its hash.
	CommandClassOutput CommandClass = 4
)

// CommandClassRecorded reports whether the record holds the whole result
// of a command of class, rather than its hash.
func CommandClassRecorded(class CommandClass) bool {
	return class == CommandClassHostState || class == CommandClassExternal
}

// CommandClassValid reports whether class is one of the four classes.
func CommandClassValid(class CommandClass) bool {
	return class >= CommandClassPure && class <= CommandClassOutput
}

// CommandClassRecordName is the name of a command class in the record text.
type CommandClassRecordName string

// The class names of the record text, one for each class and one for a
// number that is not a class.
const (
	CommandClassRecordNamePure      CommandClassRecordName = "pure"
	CommandClassRecordNameHostState CommandClassRecordName = "host-state"
	CommandClassRecordNameExternal  CommandClassRecordName = "external"
	CommandClassRecordNameOutput    CommandClassRecordName = "output"
	CommandClassRecordNameInvalid   CommandClassRecordName = "invalid"
)

// CommandKindRecordName is the name of a command kind in the record and
// trace text, such as FileOpen.
type CommandKindRecordName string

// CommandGroupName is a host command group of docs/Sandbox.md section 2.
type CommandGroupName string

// The host command groups of docs/Sandbox.md section 2.
const (
	CommandGroupFile        CommandGroupName = "file"
	CommandGroupNet         CommandGroupName = "net"
	CommandGroupProgram     CommandGroupName = "program"
	CommandGroupShell       CommandGroupName = "shell"
	CommandGroupTerminal    CommandGroupName = "terminal"
	CommandGroupGraphics    CommandGroupName = "graphics"
	CommandGroupInput       CommandGroupName = "input"
	CommandGroupClock       CommandGroupName = "clock"
	CommandGroupRandom      CommandGroupName = "random"
	CommandGroupEnvironment CommandGroupName = "environment"
)

// CommandClassName returns the name of class that the record text uses.
func CommandClassName(class CommandClass) CommandClassRecordName {
	switch class {
	case CommandClassPure:
		return CommandClassRecordNamePure
	case CommandClassHostState:
		return CommandClassRecordNameHostState
	case CommandClassExternal:
		return CommandClassRecordNameExternal
	case CommandClassOutput:
		return CommandClassRecordNameOutput
	}
	return CommandClassRecordNameInvalid
}

// CommandKindRow describes one kind. CommandKindRowClass is its class under
// the host provider. A provider whose result follows from the run, such as
// the memory ram disk, records the command as pure instead.
type CommandKindRow struct {
	CommandKindRowKind  CommandKind
	CommandKindRowName  CommandKindRecordName
	CommandKindRowGroup CommandGroupName
	CommandKindRowClass CommandClass
}

// CommandKindTable lists every kind in number order.
var CommandKindTable = [...]CommandKindRow{
	{CommandKindFileOpen, "FileOpen", CommandGroupFile, CommandClassHostState},
	{CommandKindFileClose, "FileClose", CommandGroupFile, CommandClassHostState},
	{CommandKindFileRead, "FileRead", CommandGroupFile, CommandClassHostState},
	{CommandKindFileWrite, "FileWrite", CommandGroupFile, CommandClassHostState},
	{CommandKindFileSeek, "FileSeek", CommandGroupFile, CommandClassHostState},
	{CommandKindFileSync, "FileSync", CommandGroupFile, CommandClassHostState},
	{CommandKindFileRemove, "FileRemove", CommandGroupFile, CommandClassHostState},
	{CommandKindDirectoryTreeCreate, "DirectoryTreeCreate", CommandGroupFile, CommandClassHostState},
	{CommandKindDirectoryTreeRemove, "DirectoryTreeRemove", CommandGroupFile, CommandClassHostState},
	{CommandKindDirectoryEntriesRead, "DirectoryEntriesRead", CommandGroupFile, CommandClassHostState},
	{CommandKindWorkingDirectoryRead, "WorkingDirectoryRead", CommandGroupFile, CommandClassHostState},

	{CommandKindNetUpdate, "NetUpdate", CommandGroupNet, CommandClassExternal},
	{CommandKindNetTCPListen, "NetTCPListen", CommandGroupNet, CommandClassExternal},
	{CommandKindNetTCPDial, "NetTCPDial", CommandGroupNet, CommandClassExternal},
	{CommandKindNetUDPListen, "NetUDPListen", CommandGroupNet, CommandClassExternal},
	{CommandKindNetUDPDial, "NetUDPDial", CommandGroupNet, CommandClassExternal},
	{CommandKindNetWrite, "NetWrite", CommandGroupNet, CommandClassOutput},
	{CommandKindNetUDPWriteTo, "NetUDPWriteTo", CommandGroupNet, CommandClassOutput},
	{CommandKindNetClose, "NetClose", CommandGroupNet, CommandClassExternal},
	{CommandKindNetTimeoutSet, "NetTimeoutSet", CommandGroupNet, CommandClassExternal},
	{CommandKindNetUDPPeerResolve, "NetUDPPeerResolve", CommandGroupNet, CommandClassExternal},

	{CommandKindProgramStart, "ProgramStart", CommandGroupProgram, CommandClassExternal},
	{CommandKindProgramStatus, "ProgramStatus", CommandGroupProgram, CommandClassExternal},
	{CommandKindProgramKill, "ProgramKill", CommandGroupProgram, CommandClassExternal},
	{CommandKindProgramWait, "ProgramWait", CommandGroupProgram, CommandClassExternal},
	{CommandKindProgramOutputRead, "ProgramOutputRead", CommandGroupProgram, CommandClassExternal},

	{CommandKindShellRun, "ShellRun", CommandGroupShell, CommandClassHostState},

	{CommandKindTerminalArgumentRead, "TerminalArgumentRead", CommandGroupTerminal, CommandClassExternal},
	{CommandKindTerminalInputLineRead, "TerminalInputLineRead", CommandGroupTerminal, CommandClassExternal},
	{CommandKindTerminalOutputWrite, "TerminalOutputWrite", CommandGroupTerminal, CommandClassOutput},
	{CommandKindTerminalSizeGet, "TerminalSizeGet", CommandGroupTerminal, CommandClassExternal},
	{CommandKindTerminalRawSet, "TerminalRawSet", CommandGroupTerminal, CommandClassExternal},
	{CommandKindTerminalKeyRead, "TerminalKeyRead", CommandGroupTerminal, CommandClassExternal},
	{CommandKindTerminalControlWrite, "TerminalControlWrite", CommandGroupTerminal, CommandClassOutput},

	{CommandKindGraphicsWindowOpen, "GraphicsWindowOpen", CommandGroupGraphics, CommandClassExternal},
	{CommandKindGraphicsWindowClose, "GraphicsWindowClose", CommandGroupGraphics, CommandClassExternal},
	{CommandKindGraphicsFrameBegin, "GraphicsFrameBegin", CommandGroupGraphics, CommandClassExternal},
	{CommandKindGraphicsDraw, "GraphicsDraw", CommandGroupGraphics, CommandClassOutput},
	{CommandKindGraphicsFramePresent, "GraphicsFramePresent", CommandGroupGraphics, CommandClassOutput},

	{CommandKindInputPoll, "InputPoll", CommandGroupInput, CommandClassExternal},

	{CommandKindClockNow, "ClockNow", CommandGroupClock, CommandClassExternal},
	{CommandKindClockSleep, "ClockSleep", CommandGroupClock, CommandClassExternal},

	{CommandKindRandomSeedRead, "RandomSeedRead", CommandGroupRandom, CommandClassExternal},

	{CommandKindEnvironmentVariableRead, "EnvironmentVariableRead", CommandGroupEnvironment, CommandClassExternal},
}

// CommandKindRowOf returns the row of kind, and false for a number that is
// not a kind.
func CommandKindRowOf(kind CommandKind) (CommandKindRow, bool) {
	low, high := 0, len(CommandKindTable)
	for low < high {
		middle := (low + high) / 2
		switch row := CommandKindTable[middle]; {
		case row.CommandKindRowKind == kind:
			return row, true
		case row.CommandKindRowKind < kind:
			low = middle + 1
		default:
			high = middle
		}
	}
	return CommandKindRow{}, false
}

// CommandKindName returns the name of kind, or its number for a number that
// is not a kind.
func CommandKindName(kind CommandKind) CommandKindRecordName {
	if row, found := CommandKindRowOf(kind); found {
		return row.CommandKindRowName
	}
	return CommandKindRecordName("kind-" + strconv.FormatUint(uint64(kind), 10))
}
