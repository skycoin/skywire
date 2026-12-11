// Package cxshell is a shell that runs inside the executor, decision D172.
// It is websh (github.com/0magnet/websh/shell): the mvdan.cc/sh interpreter
// with its in-process applets, on the sandbox.FileSystem backing of the run
// through websh's backingfs. No host path, process, network or clock is
// touched, and a script gives the same output and the same file tree on
// every backing and host.
package cxshell

import (
	"bytes"
	"context"
)

// Exit codes of a run that did not get to run the whole script.
const (
	ExitCodeRefused     = 2
	ExitCodeUnavailable = 127
	ExitCodeBudget      = 124
)

// CommandBudgetDefault is how many simple commands a run may start before
// it stops with ExitCodeBudget, which ends a loop that never ends the same
// way on every host.
const CommandBudgetDefault = 1_000_000

// OutputLimitDefault is how many bytes of standard output or of standard
// error a run keeps before it stops with ExitCodeBudget.
const OutputLimitDefault = 16 << 20

// Identity is what hostname and uname print in cxshell.
const Identity = "cxshell"

// RunText runs script with options and returns its exit code, standard
// output and standard error, for a host that wants them as text.
// VIOLATION STRHOT-372: B, the shell script, paths and output are Go strings inside websh, #412.
func RunText(ctx context.Context, script ScriptText, options Options) (int, RunOutputText, RunOutputText) {
	var stdout, stderr bytes.Buffer
	options.OptionsStdout, options.OptionsStderr = &stdout, &stderr
	code := Run(ctx, script, options)
	return code, RunOutputText(stdout.String()), RunOutputText(stderr.String())
}
