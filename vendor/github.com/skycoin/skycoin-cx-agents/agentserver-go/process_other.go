//go:build !unix

package agentserver

import "os/exec"

func processGroupSet(cmd *exec.Cmd) {}

func processGroupEnd(cmd *exec.Cmd) {
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
}
