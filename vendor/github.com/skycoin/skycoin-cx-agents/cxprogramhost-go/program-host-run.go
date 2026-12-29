// Package cxprogramhost runs a cx program inside the calling process with
// cx.ProgramRun and answers its run client calls in Go, so cx-agent runs
// where no process can be started: the skywire wasm visor desk, or a visor
// app on a phone.
//
// An osproc.Run whose words start with the ++host-client-command of the
// arguments (backendstore when it has none) is answered as backendstore
// answers post, head, listdir and mkdir. A code tool command goes to
// RunOptionsCodeToolRun. Any other command fails to start. A replay makes no
// post, so it needs no network.
package cxprogramhost

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	fileopcodes "github.com/skycoin/skycoin-cx/t5-cx-library-fileopcodes"
	cx "github.com/skycoin/skycoin-cx/t8-cx-command-cx"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	modelbackend "github.com/skycoin/skycoin-cx-agents/modelbackend-go"
)

// hostClientCommandDefault is the run client cx-agent calls when its
// arguments name none.
const hostClientCommandDefault = "backendstore"

// RunOptions is where a program run writes and how it reaches the model.
type RunOptions struct {
	RunOptionsStdoutWriter io.Writer
	RunOptionsStderrWriter io.Writer
	// RunOptionsHTTPClient sends the posts and heads of the run client.
	RunOptionsHTTPClient *http.Client
	// RunOptionsStopContext stops the program when it is done. Nil runs the
	// program to its end.
	RunOptionsStopContext context.Context
	// RunOptionsBuiltInAgentRoot is where the built in cx-agent sources are
	// written for a run, os.TempDir when empty.
	RunOptionsBuiltInAgentRoot string
	// RunOptionsCodeToolRun answers a code tool call of cx-agent, which runs
	// the ++code-tool-command. It may wait for a person, so it has no time
	// limit. Nil refuses every code tool.
	RunOptionsCodeToolRun func(toolName string, toolInputJSONText []byte) (toolOutput string, err error)
}

// Run runs the cx program of arguments, on the host's files, and returns
// its exit code. A program stopped by RunOptionsStopContext returns
// valuetypes.CXRuntimeStopped.
func Run(arguments []string, options RunOptions) (code int) {
	stderr := options.RunOptionsStderrWriter
	arguments, agentFolder, err := builtInAgentArguments(arguments, options.RunOptionsBuiltInAgentRoot)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "cxprogramhost: writing the built in cx-agent:", err)
		return 2
	}
	if agentFolder != "" {
		defer func() { _ = os.RemoveAll(agentFolder) }()
	}
	clientWords, closed := api.RunClientCommandWords(argumentTextOf(arguments, "host-client-command", hostClientCommandDefault))
	if !closed || len(clientWords) == 0 {
		_, _ = fmt.Fprintln(stderr, "cxprogramhost: the ++host-client-command has no words")
		return 2
	}
	codeToolWords, closed := api.RunClientCommandWords(argumentTextOf(arguments, "code-tool-command", ""))
	if !closed {
		_, _ = fmt.Fprintln(stderr, "cxprogramhost: the ++code-tool-command has an open quote")
		return 2
	}
	answerer := hostClientAnswerer{clientWords: clientWords, client: options.RunOptionsHTTPClient, folder: sandboxOf(arguments), codeToolWords: codeToolWords, codeToolRun: options.RunOptionsCodeToolRun}
	defer func() {
		if recovered := recover(); recovered != nil {
			_, _ = fmt.Fprintf(stderr, "cx panic: %v\n", recovered)
			code = 2
		}
	}()
	return cx.ProgramRun(append([]string{"--file-system=os"}, arguments...), cx.ProgramRunOptions{
		ProgramRunOptionsStdoutWriter:     options.RunOptionsStdoutWriter,
		ProgramRunOptionsStderrWriter:     stderr,
		ProgramRunOptionsOsprocCommandRun: answerer.osprocAnswer,
		ProgramRunOptionsStopContext:      options.RunOptionsStopContext,
	})
}

// RunStopped reports whether code is the exit code of a run that its stop
// context stopped.
func RunStopped(code int) bool {
	return code == int(valuetypes.CXRuntimeStopped)
}

// argumentTextOf is the last ++argumentName=TEXT of arguments, or
// textDefault without one.
func argumentTextOf(arguments []string, argumentName, textDefault string) string {
	text := textDefault
	for _, argument := range arguments {
		if argumentText, found := strings.CutPrefix(argument, "++"+argumentName+"="); found {
			text = argumentText
		}
	}
	return text
}

// sandboxOf is the last --sandbox of arguments, empty for the working
// directory.
func sandboxOf(arguments []string) string {
	folder := ""
	for _, argument := range arguments {
		if sandboxText, found := strings.CutPrefix(strings.TrimLeft(argument, "-"), "sandbox="); found && strings.HasPrefix(argument, "-") {
			folder = sandboxText
		}
	}
	return folder
}

// hostClientAnswerer answers the osproc.Run calls of one program run.
type hostClientAnswerer struct {
	clientWords []string
	client      *http.Client
	// folder is where a relative osproc directory starts, the sandbox of
	// the program, as cx runs a process there.
	folder string
	// codeToolWords start a code tool command, which codeToolRun answers.
	codeToolWords []string
	codeToolRun   func(toolName string, toolInputJSONText []byte) (toolOutput string, err error)
}

// osprocAnswer answers osproc.Run: a run client command with what
// backendstore prints and its exit code, any other command as a program
// that did not start.
func (answerer hostClientAnswerer) osprocAnswer(command []byte, _ int32, commandTimeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, answer []byte) {
	words, closed := api.RunClientCommandWords(string(command))
	switch {
	case !closed:
		return fileopcodes.OsprocRunStartFailed, 0, nil
	case len(words) == 0:
		return fileopcodes.OsprocRunEmptyCommand, 0, nil
	case answerer.codeToolRun != nil && len(answerer.codeToolWords) > 0 && len(words) > len(answerer.codeToolWords) && slices.Equal(words[:len(answerer.codeToolWords)], answerer.codeToolWords):
		output, err := answerer.codeToolOutput(string(directory), words[len(answerer.codeToolWords):])
		if err != nil {
			return 0, 1, []byte("cxprogramhost: " + err.Error() + "\n")
		}
		return 0, 0, []byte(output)
	case len(words) <= len(answerer.clientWords) || !slices.Equal(words[:len(answerer.clientWords)], answerer.clientWords):
		return fileopcodes.OsprocRunStartFailed, 0, nil
	}
	ctx := context.Background()
	if commandTimeoutMilliseconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(commandTimeoutMilliseconds)*time.Millisecond)
		defer cancel()
	}
	folder := string(directory)
	if !filepath.IsAbs(folder) {
		folder = filepath.Join(answerer.folder, folder)
	}
	output, err := answerer.hostClientOutput(ctx, folder, words[len(answerer.clientWords):])
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fileopcodes.OsprocRunTimeout, 0, nil
	}
	if err != nil {
		return 0, 1, []byte("cxprogramhost: " + err.Error() + "\n")
	}
	return 0, 0, output
}

// codeToolOutput runs the code tool of "-name TOOL -input FILE" with the
// input in FILE below directory.
func (answerer hostClientAnswerer) codeToolOutput(directory string, toolWords []string) (string, error) {
	flags := flag.NewFlagSet("code tool", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	toolName := flags.String("name", "", "tool the model called")
	inputPath := flags.String("input", "", "file holding the input of the tool as JSON")
	if err := flags.Parse(toolWords); err != nil {
		return "", err
	}
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(answerer.folder, directory)
	}
	if !filepath.IsAbs(*inputPath) {
		*inputPath = filepath.Join(directory, *inputPath)
	}
	toolInputJSONText, err := os.ReadFile(*inputPath)
	if err != nil {
		return "", err
	}
	return answerer.codeToolRun(*toolName, toolInputJSONText)
}

// hostClientOutput is what backendstore prints for operationWords, run in
// directory.
func (answerer hostClientAnswerer) hostClientOutput(ctx context.Context, directory string, operationWords []string) ([]byte, error) {
	operation := operationWords[0]
	if operation != "post" && operation != "head" && operation != "listdir" && operation != "mkdir" {
		return nil, fmt.Errorf("the client operation %q is not post, head, listdir or mkdir", operation)
	}
	flags := flag.NewFlagSet(operation, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	requestURL := flags.String("url", "", "URL to post to or send HEAD to")
	body := flags.String("body", "", "file holding the request body")
	root := flags.String("root", "", "folder to list, or holding the spiffs/ folder of the image references")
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
	switch operation {
	case "post":
		return answerer.hostClientPost(ctx, *requestURL, path(*body), path(*root))
	case "head":
		return answerer.hostClientHead(ctx, *requestURL), nil
	case "listdir":
		if *root == "" {
			*root = "spiffs"
		}
		listing, err := api.RunClientListDirText(path(*root))
		return []byte(listing), err
	case "mkdir":
		if *root == "" {
			*root = "spiffs"
		}
		return nil, api.RunClientParentFolderMake(path(*root), path(*pathFile))
	}
	return nil, fmt.Errorf("the client operation %q is not post, head, listdir or mkdir", operation)
}

// hostClientPost posts the request in bodyPath to requestURL and answers
// the status line and the reply, as backendstore post prints them. The
// images the request names are read below imageRoot.
func (answerer hostClientAnswerer) hostClientPost(ctx context.Context, requestURL, bodyPath, imageRoot string) ([]byte, error) {
	body, err := os.ReadFile(bodyPath)
	if err != nil {
		return nil, err
	}
	var images []modelbackend.Image
	if modelbackend.ImageReferenceHas(body) {
		resolved, found, err := modelbackend.ImageReferencesResolve(body, imageRoot)
		if err != nil {
			answer := fmt.Appendf(nil, "%d\n", http.StatusBadRequest)
			return append(answer, modelbackend.ImageErrorReply(err)...), nil
		}
		body, images = resolved, found
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := answerer.httpClient().Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	reply, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	answer := fmt.Appendln(nil, modelbackend.ProviderReplyStatusLine(response.StatusCode, images, modelbackend.RetryAfterSecondsTextRead(response.Header.Get("Retry-After"), time.Now())))
	return append(answer, reply...), nil
}

// hostClientHead answers "ok" and the Date header of a HEAD to requestURL
// on two lines, or "error", as backendstore head prints them.
func (answerer hostClientAnswerer) hostClientHead(ctx context.Context, requestURL string) []byte {
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, requestURL, nil)
	if err != nil {
		return []byte("error\n")
	}
	response, err := answerer.httpClient().Do(request)
	if err != nil {
		return []byte("error\n")
	}
	_ = response.Body.Close()
	return []byte("ok\n" + response.Header.Get("Date"))
}

// httpClient is the client of the run, http.DefaultClient when none was
// given.
func (answerer hostClientAnswerer) httpClient() *http.Client {
	if answerer.client == nil {
		return http.DefaultClient
	}
	return answerer.client
}
