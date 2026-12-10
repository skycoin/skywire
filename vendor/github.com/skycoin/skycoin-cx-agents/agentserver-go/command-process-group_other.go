//go:build !unix

package agentserver

import "os/exec"

func commandGroupSet(cmd *exec.Cmd) {}

func commandGroupEnd(cmd *exec.Cmd) {
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
}
