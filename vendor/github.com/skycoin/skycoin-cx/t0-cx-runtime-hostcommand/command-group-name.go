package hostcommand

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
