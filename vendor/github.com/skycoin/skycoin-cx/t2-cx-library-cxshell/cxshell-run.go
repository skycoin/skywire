//go:build !(tinygo && js)

package cxshell

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0magnet/websh/shell/backingfs"
	"mvdan.cc/sh/v3/interp"
)

// run is the state of one Run shared by its hooks.
type run struct {
	runOptions  Options
	runCommands atomic.Int64
	runOutputs  [2]*outputLimited
	runClock    atomic.Int64
}

// runSleep moves the clock of the run on instead of waiting.
func (cxRun *run) runSleep(ctx context.Context, sleepNanoseconds time.Duration) error {
	cxRun.runClock.Add(int64(sleepNanoseconds / time.Second))
	return ctx.Err()
}

// runUnavailable is the websh Exec hook, which every command that is not an
// applet or a builtin reaches. cxshell runs no program, so it fails.
func (cxRun *run) runUnavailable(ctx context.Context, args []string) (int, bool) {
	if args[0] == commandRefused {
		diagnosticWrite(interp.HandlerCtx(ctx).Stderr, "cxshell: %s\n", strings.Join(args[1:], " "))
		return ExitCodeRefused, true
	}
	diagnosticWrite(interp.HandlerCtx(ctx).Stderr, "cxshell: %s: not available in cxshell, it runs no host programs and has no network\n", args[0])
	return ExitCodeUnavailable, true
}

// runCall sees every simple command after expansion, before websh. It
// counts the budget, refuses the builtins that read the host, wait on time
// or run jobs, and checks the code eval, source and trap are about to run.
func (cxRun *run) runCall(ctx context.Context, args []string) ([]string, error) {
	if cxRun.runCommands.Add(1) > int64(cxRun.runOptions.OptionsCommandBudget) {
		return nil, errBudget
	}
	if cxRun.runOutputs[0].outputLimitedReached.Load() || cxRun.runOutputs[1].outputLimitedReached.Load() {
		return nil, errOutputLimit
	}
	switch args[0] {
	case "jobs", "kill", "disown", "fg", "bg", "wait", "times", "type", "command", "hash", "builtin", "enable", "ulimit", "suspend", "exec", "coproc", "compgen", "history":
		return refusedCall(refusalReasonText(args[0] + ": not available in cxshell, it has no processes or jobs and reads nothing of the host")), nil
	case "pwd":
		return []string{"pwd"}, nil
	case "test", "[":
		for _, arg := range args[1:] {
			if arg == "-O" || arg == "-G" || arg == "-t" {
				return refusedCall(refusalReasonText(args[0] + " " + arg + ": not available in cxshell, files have no owner and there is no terminal")), nil
			}
		}
	case "eval", "trap":
		if refusal := refusalOfText(ScriptText(strings.Join(args[1:], " "))); refusal != "" {
			return refusedCall(refusalReasonText(args[0]+": ") + refusal), nil
		}
	case "source", ".", "sh", "bash":
		if refusal := cxRun.runScriptRefusal(ctx, args); refusal != "" {
			return refusedCall(refusalReasonText(args[0]+": ") + refusal), nil
		}
	case "declare", "typeset", "local":
		for _, arg := range args[1:] {
			if strings.HasPrefix(arg, "-") && strings.Contains(arg, "n") {
				return refusedCall(refusalReasonText(args[0] + " -n: not available in cxshell, a name reference could read $$ or $PPID")), nil
			}
		}
	}
	return args, nil
}

// runScriptRefusal checks the script source, sh and bash are about to run:
// the text after -c, or the file named.
func (cxRun *run) runScriptRefusal(ctx context.Context, args []string) refusalReasonText {
	switch {
	case len(args) > 2 && args[1] == "-c":
		return refusalOfText(ScriptText(args[2]))
	case len(args) > 1 && !strings.HasPrefix(args[1], "-"):
		filesystem := backingfs.New(fileSystemBacking{fileSystem: cxRun.runOptions.OptionsFileSystem})
		scriptPath := args[1]
		if !strings.HasPrefix(scriptPath, "/") {
			scriptPath = interp.HandlerCtx(ctx).Dir + "/" + scriptPath
		}
		file, err := filesystem.Open(scriptPath)
		if err != nil {
			return ""
		}
		content, err := io.ReadAll(file)
		if closeError := file.Close(); err != nil || closeError != nil {
			return ""
		}
		return refusalOfText(ScriptText(content))
	case len(args) > 1:
		return ""
	}
	return "a script on standard input is not available in cxshell, give it with -c or a file"
}
