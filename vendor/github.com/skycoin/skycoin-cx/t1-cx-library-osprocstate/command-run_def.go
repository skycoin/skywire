// VIOLATION HOST-116: P, holds a process of the host and its channel. It needs the new command
// cx-host-abi.executable_start.

// Package osprocstate holds the processes that a run started with
// osproc.RunStart, see docs/RunState.md.
package osprocstate

import "os/exec"

// CommandRun is one process of osproc.RunStart. CommandRunDone is closed when
// the process has ended and its streams are read, after CommandRunWaitError
// is set. The goroutine that waits holds these two and never the object.
type CommandRun struct {
	CommandRunCommand   *exec.Cmd
	CommandRunDone      chan struct{}
	CommandRunWaitError *error
}
