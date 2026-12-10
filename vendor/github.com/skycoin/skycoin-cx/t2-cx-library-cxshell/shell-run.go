//go:build !(tinygo && js)

package cxshell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0magnet/websh/shell"
	"github.com/0magnet/websh/shell/backingfs"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// appletsLeftOut are the websh applets that read a terminal or the browser,
// or wipe the file system. websh keeps them, cxshell does not run them.
var appletsLeftOut = []string{"edit", "less", "more", "imgcat", "a11y", "clear", "reset-fs", "help", "websh-help"}

// environmentFixed is the environment every run starts from.
var environmentFixed = []string{"HOME=/", "PATH=/bin", "UID=0", "EUID=0", "GID=0", "USER=cx", "HOSTNAME=" + Identity, "SHELL=/bin/sh", "LANG=C", "LC_ALL=C"}

// errBudget stops a run that started more commands than its budget.
var errBudget = errors.New("cxshell: the command budget is spent")

// errOutputLimit stops a run whose output passed the limit.
var errOutputLimit = errors.New("cxshell: the output limit is reached")

// run is the state of one Run shared by its hooks.
type run struct {
	runOptions  Options
	runCommands atomic.Int64
	runOutputs  [2]*outputLimited
	runClock    atomic.Int64
}

// CommandNames returns the commands cxshell runs besides the interpreter
// builtins, sorted.
func CommandNames() []CommandName {
	var commandNames []CommandName
	for _, appletName := range shell.AppletNames() {
		if !slices.Contains(appletsLeftOut, appletName) {
			commandNames = append(commandNames, CommandName(appletName))
		}
	}
	return commandNames
}

// Run runs script and returns its exit code. A script that does not parse,
// or that uses something cxshell refuses, writes why to the standard error
// and returns ExitCodeRefused without running.
// VIOLATION STRHOT-371: B, the shell script, paths and output are Go strings inside websh, #412.
func Run(ctx context.Context, script ScriptText, options Options) int {
	if options.OptionsCommandBudget == 0 {
		options.OptionsCommandBudget = CommandBudgetDefault
	}
	if options.OptionsOutputLimit == 0 {
		options.OptionsOutputLimit = OutputLimitDefault
	}
	stderr := options.OptionsStderr
	if stderr == nil {
		stderr = io.Discard
	}
	stdout := options.OptionsStdout
	if stdout == nil {
		stdout = io.Discard
	}
	stdin := options.OptionsStdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	cxRun := &run{runOptions: options}
	cxRun.runClock.Store(options.OptionsClock)
	limitedStdout := &outputLimited{outputLimitedWriter: stdout, outputLimitedLeft: options.OptionsOutputLimit}
	limitedStderr := &outputLimited{outputLimitedWriter: stderr, outputLimitedLeft: options.OptionsOutputLimit}
	cxRun.runOutputs = [2]*outputLimited{limitedStdout, limitedStderr}

	file, err := syntax.NewParser().Parse(strings.NewReader(string(script)), Identity)
	if err != nil {
		diagnosticWrite(stderr, "cxshell: %v\n", err)
		return ExitCodeRefused
	}
	if refusal := refusalOf(file); refusal != "" {
		diagnosticWrite(stderr, "cxshell: %s\n", refusal)
		return ExitCodeRefused
	}
	websh, err := shell.NewWithOptions(shell.Options{
		FS:               backingfs.New(fileSystemBacking{fileSystem: options.OptionsFileSystem}),
		Stdin:            stdin,
		Stdout:           limitedStdout,
		Stderr:           limitedStderr,
		Environment:      append(append([]string(nil), environmentFixed...), options.OptionsEnvironment...),
		Directory:        "/",
		Clock:            func() time.Time { return time.Unix(cxRun.runClock.Load(), 0).UTC() },
		Sleep:            cxRun.runSleep,
		Hostname:         Identity,
		Uname:            Identity,
		AppletsLeftOut:   appletsLeftOut,
		BinStubsSkipped:  true,
		LongListingOwner: "cx",
		CallFirst:        cxRun.runCall,
	})
	if err != nil {
		diagnosticWrite(stderr, "cxshell: %v\n", err)
		return ExitCodeRefused
	}
	websh.Exec = cxRun.runUnavailable
	defer websh.StopJobs()
	if err := interp.Params(append([]string{"--"}, options.OptionsArguments...)...)(websh.Runner); err != nil {
		diagnosticWrite(stderr, "cxshell: %v\n", err)
		return ExitCodeRefused
	}
	err = websh.Runner.Run(ctx, file)
	if limitedStdout.outputLimitedReached.Load() || limitedStderr.outputLimitedReached.Load() {
		err = errOutputLimit
	}
	var status interp.ExitStatus
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errBudget), errors.Is(err, errOutputLimit):
		diagnosticWrite(stderr, "%v\n", err)
		return ExitCodeBudget
	case errors.As(err, &status):
		return int(status)
	}
	diagnosticWrite(stderr, "cxshell: %v\n", err)
	return 1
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

// outputLimited passes writes on until its limit and then fails them.
type outputLimited struct {
	outputLimitedWriter  io.Writer
	outputLimitedLeft    int
	outputLimitedReached atomic.Bool
	outputLimitedLock    sync.Mutex
}

func (output *outputLimited) Write(buffer []byte) (int, error) {
	output.outputLimitedLock.Lock()
	defer output.outputLimitedLock.Unlock()
	if len(buffer) > output.outputLimitedLeft {
		written, err := output.outputLimitedWriter.Write(buffer[:output.outputLimitedLeft])
		output.outputLimitedLeft = 0
		output.outputLimitedReached.Store(true)
		if err != nil {
			return written, err
		}
		return written, errOutputLimit
	}
	output.outputLimitedLeft -= len(buffer)
	return output.outputLimitedWriter.Write(buffer)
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

// commandRefused is the command runCall swaps a refused call for, so the
// refusal fails that command with ExitCodeRefused and the script goes on,
// as an unknown command would.
const commandRefused = "cxshell:refused"

// refusalReasonText says why cxshell refuses a script or a command.
type refusalReasonText string

// refusedCall returns the call websh runs in place of a refused one, as
// the argument words websh takes.
func refusedCall(reason refusalReasonText) []string {
	return []string{commandRefused, string(reason)}
}

// refusalOfText parses script and returns why cxshell refuses it, or "".
func refusalOfText(script ScriptText) refusalReasonText {
	file, err := syntax.NewParser().Parse(strings.NewReader(string(script)), Identity)
	if err != nil {
		return ""
	}
	return refusalOf(file)
}

// shellVariableName is the name of a shell variable as the parsed script
// spells it.
type shellVariableName string

// variablesHost are the variables the interpreter computes from the host or
// a random source, whatever the environment holds.
var variablesHost = map[shellVariableName]bool{"$": true, "PPID": true, "RANDOM": true, "SRANDOM": true, "BASHPID": true}

// refusalOf returns why cxshell refuses to run file, or "". Background jobs,
// coprocesses, time, process substitution and the variables of
// variablesHost depend on the host, its clock or a random source.
// VIOLATION STRHOT-373: B, the shell script, paths and output are Go strings inside websh, #412.
func refusalOf(file *syntax.File) refusalReasonText {
	var refusal refusalReasonText
	syntax.Walk(file, func(node syntax.Node) bool {
		if refusal != "" {
			return false
		}
		switch typed := node.(type) {
		case *syntax.Stmt:
			if typed.Background {
				refusal = "& (a background job) is not available in cxshell, a script runs in order"
			}
			if typed.Coprocess {
				refusal = "|& coproc is not available in cxshell"
			}
		case *syntax.DeclClause:
			for _, assign := range typed.Args {
				if assign.Naked && assign.Value != nil && strings.HasPrefix(assign.Value.Lit(), "-") && strings.Contains(assign.Value.Lit(), "n") {
					refusal = refusalReasonText(typed.Variant.Value + " -n is not available in cxshell, a name reference could read $$ or $PPID")
				}
			}
		case *syntax.CoprocClause:
			refusal = "coproc is not available in cxshell"
		case *syntax.TimeClause:
			refusal = "time is not available in cxshell, it has no clock"
		case *syntax.ProcSubst:
			refusal = "process substitution is not available in cxshell"
		case *syntax.ParamExp:
			if typed.Param != nil && variablesHost[shellVariableName(typed.Param.Value)] {
				refusal = refusalReasonText("$" + typed.Param.Value + " is not available in cxshell, it would differ between runs")
			}
			if typed.Excl && typed.Names == 0 && typed.Index == nil {
				refusal = "${!name} indirection is not available in cxshell"
			}
		case *syntax.UnaryTest:
			if typed.Op == syntax.TsUsrOwn || typed.Op == syntax.TsGrpOwn || typed.Op == syntax.TsFdTerm {
				refusal = refusalReasonText(typed.Op.String() + " is not available in cxshell, files have no owner and there is no terminal")
			}
		case *syntax.ArithmExp, *syntax.ArithmCmd, *syntax.LetClause, *syntax.CStyleLoop:
			refusal = refusalArithmetic(node)
		}
		return refusal == ""
	})
	return refusal
}

// refusalArithmetic finds a bare name of variablesHost in arithmetic, where
// it is read without a $.
// VIOLATION STRHOT-374: B, the shell script, paths and output are Go strings inside websh, #412.
func refusalArithmetic(node syntax.Node) refusalReasonText {
	var refusal refusalReasonText
	syntax.Walk(node, func(inner syntax.Node) bool {
		if word, found := inner.(*syntax.Word); found && variablesHost[shellVariableName(word.Lit())] {
			refusal = refusalReasonText(word.Lit() + " is not available in cxshell, it would differ between runs")
		}
		return refusal == ""
	})
	return refusal
}

// diagnosticWrite formats a message to the standard error. A failed write
// is dropped, as there is nowhere left to report it.
// VIOLATION STRHOT-375: B, the shell script, paths and output are Go strings inside websh, #412.
func diagnosticWrite(writer io.Writer, format string, arguments ...any) {
	if _, err := fmt.Fprintf(writer, format, arguments...); err != nil {
		return
	}
}
