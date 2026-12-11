// Package hostcommand is the command layer of the CX execution environment,
// docs/Sandbox.md section 2. It holds the command kinds, the fixed shape
// Command and CommandResult with their byte encoding, and the Provider
// interface that runs commands.
package hostcommand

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
