package agentserver

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	cx "github.com/skycoin/skycoin-cx/t11-cx-command-cx"
	fileopcodes "github.com/skycoin/skycoin-cx/t5-cx-library-fileopcodes"
	core "github.com/skycoin/skycoin-cx/t5-cx-runtime-core"
)

// turnRunnerEmbedded runs the cx program of a turn inside the server with
// cx.ProgramRun, the way the cx command runs a program. The run client
// commands of the turn are answered in Go by runClientCommandAnswer, and no
// other program is started, so the runner works where a process cannot be
// started.
type turnRunnerEmbedded struct{}

// turnEmbeddedOptions are the cx flags the embedded runner takes, the ones
// turnArguments gives.
type turnEmbeddedOptions struct {
	enable   string
	sandbox  string
	executor string
	trace    string
	// sourceArguments are the source paths and ++ arguments, in order.
	sourceArguments []string
}

// turnEmbeddedOptionsParse reads the cx arguments of a turn. A relative
// path is made relative to folder, where cx would run.
func turnEmbeddedOptionsParse(arguments []string, folder string) (turnEmbeddedOptions, error) {
	options := turnEmbeddedOptions{executor: string(core.ExecutorAuto)}
	inFolder := func(path string) string {
		if path == "" || filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(folder, path)
	}
	for _, argument := range arguments {
		if strings.HasPrefix(argument, "++") {
			options.sourceArguments = append(options.sourceArguments, argument)
			continue
		}
		flagName, flagText, found := strings.Cut(strings.TrimLeft(argument, "-"), "=")
		if !strings.HasPrefix(argument, "-") {
			options.sourceArguments = append(options.sourceArguments, inFolder(argument))
			continue
		}
		if !found {
			return options, fmt.Errorf("the in-process runner takes cx flags as --name=value, not %q", argument)
		}
		switch flagName {
		case "enable":
			options.enable = flagText
		case "sandbox":
			options.sandbox = inFolder(flagText)
		case "executor":
			options.executor = flagText
		case "trace":
			options.trace = inFolder(flagText)
		default:
			return options, fmt.Errorf("the in-process runner does not take the cx flag --%s", flagName)
		}
	}
	if options.sandbox == "" {
		options.sandbox = folder
	}
	return options, nil
}

// cxArguments are the arguments of cx.ProgramRun for options, every path
// absolute.
func (options turnEmbeddedOptions) cxArguments() []string {
	arguments := []string{"--output-mode=batch", "--sandbox=" + options.sandbox, "--executor=" + options.executor}
	if options.enable != "" {
		arguments = append(arguments, "--enable="+options.enable)
	}
	if options.trace != "" {
		arguments = append(arguments, "--trace="+options.trace)
	}
	return append(arguments, options.sourceArguments...)
}

// turnEmbeddedRun is the state of the embedded run while it runs. The run
// loop calls osprocAnswer on its own goroutine, one call at a time.
type turnEmbeddedRun struct {
	ctx     context.Context
	program turnProgram
	// clientWords are the words of the turn's ++host-client-command.
	clientWords []string
}

func (turnRunnerEmbedded) turnProgramRun(ctx context.Context, program turnProgram) turnProgramEnd {
	options, err := turnEmbeddedOptionsParse(program.arguments, program.folder)
	if err != nil {
		return turnProgramEnd{exitCode: -1, err: err}
	}
	clientWords, closed := api.RunClientCommandWords(program.clientCommand)
	if !closed || len(clientWords) == 0 {
		return turnProgramEnd{exitCode: -1, err: fmt.Errorf("the client command %q has no words", program.clientCommand)}
	}
	state := &turnEmbeddedRun{ctx: ctx, program: program, clientWords: clientWords}
	return turnProgramEnd{exitCode: state.programRun(options)}
}

// programRun runs the program of options with cx.ProgramRun and returns its
// exit code, -1 for a cancelled turn.
func (state *turnEmbeddedRun) programRun(options turnEmbeddedOptions) (code int) {
	defer func() {
		if recovered := recover(); recovered != nil {
			fmt.Fprintf(state.program.stderr, "cx panic: %v\n", recovered)
			code = 2
		}
	}()
	code = cx.ProgramRun(options.cxArguments(), cx.ProgramRunOptions{
		ProgramRunOptionsStdoutWriter:     state.program.stdout,
		ProgramRunOptionsStderrWriter:     state.program.stderr,
		ProgramRunOptionsOsprocCommandRun: state.osprocAnswer,
		ProgramRunOptionsStopContext:      state.ctx,
	})
	if code == int(valuetypes.CXRuntimeStopped) {
		return -1
	}
	return code
}

// osprocAnswer answers osproc.Run: a run client command by the turn's
// clientAnswer, any other command as a program that did not start. cx cuts
// the answer to outputMostBytes and traces it. A cancelled turn gets the start failed
// result, and the stop context ends the run.
func (state *turnEmbeddedRun) osprocAnswer(command []byte, outputMostBytes int32, commandTimeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, answer []byte) {
	words, closed := api.RunClientCommandWords(string(command))
	switch {
	case state.ctx.Err() != nil:
		return state.osprocAnswerCancelled()
	case !closed:
		runError = fileopcodes.OsprocRunStartFailed
	case len(words) == 0:
		runError = fileopcodes.OsprocRunEmptyCommand
	case len(words) < len(state.clientWords) || !stringsEqual(words[:len(state.clientWords)], state.clientWords):
		runError = fileopcodes.OsprocRunStartFailed
	default:
		folder := string(directory)
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(state.program.folder, folder)
		}
		answer, exitCode = state.program.clientAnswer(state.ctx, folder, words[len(state.clientWords):])
	}
	if state.ctx.Err() != nil {
		return state.osprocAnswerCancelled()
	}
	return runError, exitCode, answer
}

// turnEmbeddedStopSettle is how long a cancelled call waits for cx to see the
// stop, which context.AfterFunc sets on its own goroutine. Without it the
// program can act on the start failed result first, and a program that then
// ends by itself leaves a tape that a resume of the turn cannot read.
const turnEmbeddedStopSettle = 50 * time.Millisecond

// osprocAnswerCancelled is the answer to a call of a cancelled turn, the
// result of a program that did not start.
func (state *turnEmbeddedRun) osprocAnswerCancelled() (runError int32, exitCode int32, answer []byte) {
	time.Sleep(turnEmbeddedStopSettle)
	return fileopcodes.OsprocRunStartFailed, 0, nil
}

func stringsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// cxBuiltInRead is the version of the cx built into the server, which the
// in-process runner runs when no cx binary is found, and its features. Of
// the flags cxFeaturesRead looks for, the runner takes only --trace, and
// cx --help is not asked because it prints to the process stdout.
func cxBuiltInRead() (version string, features map[string]bool) {
	var versionText bytes.Buffer
	cx.ProgramRun([]string{"--version"}, cx.ProgramRunOptions{ProgramRunOptionsStdoutWriter: &versionText, ProgramRunOptionsStderrWriter: &versionText})
	return "built in: " + strings.TrimSpace(versionText.String()), map[string]bool{cxFeatureTrace: true}
}
