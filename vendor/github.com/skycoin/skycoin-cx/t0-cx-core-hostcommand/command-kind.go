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

// CommandKindName returns the name of kind, or its number for a number that
// is not a kind.
func CommandKindName(kind CommandKind) CommandKindRecordName {
	if row, found := CommandKindRowOf(kind); found {
		return row.CommandKindRowName
	}
	return CommandKindRecordName("kind-" + strconv.FormatUint(uint64(kind), 10))
}
