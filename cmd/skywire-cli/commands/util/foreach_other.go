//go:build !unix

// Package cliutil cmd/skywire-cli/commands/util/foreach_other.go c4-vis-cli
package cliutil

import (
	"os"
	"os/exec"
)

// foreachGroupKill leaves the default, which kills only the shell.
func foreachGroupKill(*exec.Cmd) {}

// foreachStopSignals end a run and its commands.
var foreachStopSignals = []os.Signal{os.Interrupt}
