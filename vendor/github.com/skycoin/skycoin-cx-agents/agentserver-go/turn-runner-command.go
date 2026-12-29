package agentserver

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// The -turn-runner values. process starts cx for each turn, in-process runs
// cx inside the server (turnRunnerEmbedded).
const (
	turnRunnerKindCommand  = "process"
	turnRunnerKindEmbedded = "in-process"
)

// turnRunner runs the cx program of one turn. A cancelled context ends the
// program: the server cancels it for stop, a checkpoint and the wall limit.
type turnRunner interface {
	turnProgramRun(ctx context.Context, program turnProgram) turnProgramEnd
}

// turnRunnerMake returns the runner of kind.
func turnRunnerMake(kind, cxPath string) (turnRunner, error) {
	switch kind {
	case "", turnRunnerKindCommand:
		return turnRunnerCommand{cxPath: cxPath}, nil
	case turnRunnerKindEmbedded:
		return turnRunnerEmbedded{}, nil
	}
	return nil, fmt.Errorf("-turn-runner %q is not %s or %s", kind, turnRunnerKindCommand, turnRunnerKindEmbedded)
}

// turnProgram is the cx program of a turn: the arguments of cx, the folder
// it runs in, and where its output goes.
type turnProgram struct {
	arguments []string
	folder    string
	stdout    io.Writer
	stderr    io.Writer
	// clientCommand is the ++host-client-command of the turn. The embedded
	// runner answers an osproc.Run that starts with it by clientAnswer; the
	// command runner leaves it to the run client process.
	clientCommand string
	clientAnswer  func(ctx context.Context, directory string, operationWords []string) (output []byte, exitCode int32)
}

// turnProgramEnd is how a turn's program ended. exitCode is -1 when it did
// not start or was ended by the server; err says why it did not start.
type turnProgramEnd struct {
	exitCode int
	err      error
}

// turnRunnerCommand runs cx as a child of the server in its own process
// group, which a cancel ends with the run client and any tool it started.
type turnRunnerCommand struct {
	cxPath string
}

func (runner turnRunnerCommand) turnProgramRun(ctx context.Context, program turnProgram) turnProgramEnd {
	cmd := exec.Command(runner.cxPath, program.arguments...)
	cmd.Dir = program.folder
	cmd.Env = childEnvironment()
	cmd.Stdout = program.stdout
	cmd.Stderr = program.stderr
	commandGroupSet(cmd)
	if err := cmd.Start(); err != nil {
		return turnProgramEnd{exitCode: -1, err: err}
	}
	waited := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			commandGroupEnd(cmd)
		case <-waited:
		}
	}()
	err := cmd.Wait()
	close(waited)
	commandGroupEnd(cmd)
	end := turnProgramEnd{exitCode: -1, err: err}
	if cmd.ProcessState != nil {
		end.exitCode = cmd.ProcessState.ExitCode()
	}
	return end
}

// runClientCommandAnswer answers a run client command of run found in Go,
// with what the client subcommand prints and its exit code. operationWords
// are the words after the client command, directory is where the client
// would run, which the file arguments are relative to.
func (s *server) runClientCommandAnswer(ctx context.Context, found *run, directory string, operationWords []string) ([]byte, int32) {
	answer, err := s.runClientCommandOutput(ctx, found, directory, operationWords)
	if err != nil {
		var apiError *api.Error
		if !errors.As(err, &apiError) {
			apiError = api.ErrorMake(api.CodeServerFailed, "%v", err)
		}
		return []byte("agent-server client: " + apiError.Error() + "\n"), 1
	}
	return answer, 0
}

// runClientCommandOutput is what ClientRun prints for operationWords.
func (s *server) runClientCommandOutput(ctx context.Context, found *run, directory string, operationWords []string) ([]byte, error) {
	if len(operationWords) == 0 {
		return nil, errors.New("want post, head, listdir, mkdir or tool")
	}
	operation := operationWords[0]
	flags := flag.NewFlagSet(operation, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.String("url", "", "backend URL, a name only")
	root := flags.String("root", "spiffs", "folder to list")
	body := flags.String("body", "", "file holding the request body")
	toolName := flags.String("name", "", "code tool")
	inputFile := flags.String("input", "", "file holding the tool input")
	pathFile := flags.String("path-file", "", "file holding the path of the file to write")
	if err := flags.Parse(operationWords[1:]); err != nil {
		return nil, err
	}
	path := func(fileName string) string {
		if filepath.IsAbs(fileName) {
			return fileName
		}
		return filepath.Join(directory, fileName)
	}
	if operation == "mkdir" {
		return nil, api.RunClientParentFolderMake(path(*root), path(*pathFile))
	}
	if operation == "listdir" {
		listing, err := api.RunClientListDirText(path(*root))
		return []byte(listing), err
	}
	if err := s.runClientTurnCheck(found); err != nil {
		if operation == "head" {
			return []byte("error\n"), nil
		}
		return nil, err
	}
	switch operation {
	case "post":
		request, err := os.ReadFile(path(*body))
		if err != nil {
			return nil, err
		}
		return s.runClientPostAnswer(ctx, found, request)
	case "head":
		return []byte(runClientHeadAnswer()), nil
	case "tool":
		input, err := os.ReadFile(path(*inputFile))
		if err != nil {
			return nil, err
		}
		output, err := s.runClientToolAnswer(ctx, found, *toolName, input)
		return []byte(output), err
	}
	return nil, fmt.Errorf("unknown client operation %q", operation)
}
