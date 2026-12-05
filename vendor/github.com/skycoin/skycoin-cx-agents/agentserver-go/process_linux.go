package agentserver

import (
	"os/exec"
	"syscall"
)

// processGroupSet starts the command in its own process group, so ending
// the group also ends the run client and any tool it started. Pdeathsig
// ends cx when the server dies, so no turn goes on writing into a sandbox
// the restarted server puts back to the turn start.
func processGroupSet(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// processGroupEnd kills the process group of a started command.
func processGroupEnd(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
