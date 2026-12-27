//go:build unix

// Package cliutil cmd/skywire-cli/commands/util/foreach_unix.go c4-vis-cli
package cliutil

import (
	"os"
	"os/exec"
	"syscall"
)

// foreachGroupKill makes the end of cmd's context kill the children of the
// shell too, not only the shell.
func foreachGroupKill(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// foreachStopSignals end a run and its commands.
var foreachStopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
