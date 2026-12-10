//go:build unix && !linux

package agentserver

import (
	"os/exec"
	"syscall"
)

// commandGroupSet starts the command in its own process group, so ending
// the group also ends the run client and any tool it started.
func commandGroupSet(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// commandGroupEnd kills the process group of a started command.
func commandGroupEnd(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
