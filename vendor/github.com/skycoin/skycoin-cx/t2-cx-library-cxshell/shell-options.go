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
	"io"

	sandbox "github.com/skycoin/skycoin-cx/t1-cx-runtime-sandbox"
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

// ScriptText is the shell script a run parses and runs.
type ScriptText string

// RunOutputText is the standard output or the standard error of a run.
type RunOutputText string

// CommandName is the name of a command cxshell runs besides the
// interpreter builtins.
type CommandName string

// Options are the inputs of a run other than the script. The environment
// and the arguments stay []string, the type websh and interp take them as.
type Options struct {
	// OptionsFileSystem holds every file of the run. Required.
	OptionsFileSystem sandbox.FileSystem
	// OptionsStdin is the standard input, none when nil.
	OptionsStdin io.Reader
	// OptionsStdout and OptionsStderr take the output, dropped when nil.
	OptionsStdout io.Writer
	OptionsStderr io.Writer
	// OptionsEnvironment is NAME=VALUE pairs added to the fixed
	// environment. The host environment is never read.
	OptionsEnvironment []string
	// OptionsArguments are $1, $2 and on.
	OptionsArguments []string
	// OptionsClock is the time date prints, in seconds since 1970 UTC.
	// sleep moves it on instead of waiting.
	OptionsClock int64
	// OptionsCommandBudget and OptionsOutputLimit take their defaults when 0.
	OptionsCommandBudget int
	OptionsOutputLimit   int
}

// RunText runs script with options and returns its exit code, standard
// output and standard error, for a host that wants them as text.
// VIOLATION STRHOT-372: B, the shell script, paths and output are Go strings inside websh, #412.
func RunText(ctx context.Context, script ScriptText, options Options) (int, RunOutputText, RunOutputText) {
	var stdout, stderr bytes.Buffer
	options.OptionsStdout, options.OptionsStderr = &stdout, &stderr
	code := Run(ctx, script, options)
	return code, RunOutputText(stdout.String()), RunOutputText(stderr.String())
}
