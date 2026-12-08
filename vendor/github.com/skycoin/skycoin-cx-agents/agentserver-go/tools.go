package agentserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// The run_cx code tool, run by the server (question 13). Its output has the
// form and limits of backendstore tool, so an agent sees the same text.
const (
	toolOutputMost            = 7000
	toolProgramTimeoutSeconds = 20
	toolProgramPrintMost      = 1 << 20
)

// toolResult is one tool run, for the proc event of the log.
type toolResult struct {
	toolName           string
	command            []string
	exitCode           int
	stdout             string
	stderr             string
	runError           string
	start              time.Time
	elapsedNanoseconds int64
}

// toolRun runs code tool name of the run on a copy of its spiffs/ and
// returns what the tool prints.
func (s *server) toolRun(r *run, toolName string, input []byte) (string, error) {
	s.mu.Lock()
	runRecord := runCopy(r)
	s.mu.Unlock()
	if !containsString(runRecord.CodeTools, toolName) {
		return "", api.ErrorMake(api.CodePolicyRefused, "run %s has no code tool %q", runRecord.Identifier, toolName)
	}
	toolRunResult := s.toolRunCx(runRecord, input)
	s.toolEvent(r, toolRunResult)
	return toolRunResult.output(), nil
}

func (t toolResult) output() string {
	if t.runError != "" && t.command == nil {
		return "Error: " + t.runError
	}
	stderr := t.stderr
	if t.runError != "" && stderr == "" {
		stderr = t.runError
	}
	return textCut(fmt.Sprintf("exit code %d\nstdout:\n%s\nstderr:\n%s", t.exitCode, textCut(t.stdout, 4000), textCut(stderr, 2500)), toolOutputMost)
}

func (s *server) toolRunCx(runRecord api.Run, input []byte) toolResult {
	toolRunResult := toolResult{toolName: "run_cx", start: time.Now()}
	defer func() { toolRunResult.elapsedNanoseconds = time.Since(toolRunResult.start).Nanoseconds() }()
	if s.cxPath == "" {
		// The turn that calls the tool holds the cx built in until it ends.
		toolRunResult.runError = "run_cx needs a cx binary, and this server has none (give -cx)"
		return toolRunResult
	}
	var args struct {
		Files []string `json:"files"`
		Args  []string `json:"args"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		toolRunResult.runError = "run_cx takes {\"files\": [...], \"args\": [...]}: " + err.Error()
		return toolRunResult
	}
	if len(args.Files) == 0 {
		toolRunResult.runError = "run_cx needs at least one file in files"
		return toolRunResult
	}
	var files []string
	for _, f := range args.Files {
		rel, found := strings.CutPrefix(f, "/spiffs/")
		clean, err := pathClean(rel)
		if !found || err != nil || clean == "." {
			toolRunResult.runError = f + " is not a file below /spiffs/"
			return toolRunResult
		}
		if strings.HasPrefix(clean, "-") {
			toolRunResult.runError = f + " starts with -, which cx would read as a flag"
			return toolRunResult
		}
		files = append(files, filepath.FromSlash(clean))
	}
	copyDir, err := os.MkdirTemp(filepath.Join(s.stateFolder, "scratch"), "tool-")
	if err != nil {
		toolRunResult.runError = err.Error()
		return toolRunResult
	}
	defer os.RemoveAll(copyDir)
	if err := os.CopyFS(copyDir, os.DirFS(s.sandboxSpiffs(runRecord.Sandbox))); err != nil {
		toolRunResult.runError = err.Error()
		return toolRunResult
	}
	for i, f := range files {
		if _, err := os.Stat(filepath.Join(copyDir, f)); err != nil {
			toolRunResult.runError = args.Files[i] + " does not exist"
			return toolRunResult
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), toolProgramTimeoutSeconds*time.Second)
	defer cancel()
	// cx reads no flag after the first ./ operand. Its -- is not usable,
	// because its source argument parser skips the word after one.
	command := []string{"--enable=file"}
	for _, f := range files {
		command = append(command, "."+string(filepath.Separator)+f)
	}
	for _, arg := range args.Args {
		command = append(command, "++"+arg)
	}
	toolRunResult.command = append([]string{"cx"}, command...)
	stdout := &outputCapped{limit: toolProgramPrintMost}
	stderr := &outputCapped{limit: toolProgramPrintMost}
	cmd := exec.CommandContext(ctx, s.cxPath, command...)
	cmd.Env = childEnvironment()
	cmd.Dir = copyDir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	toolRunResult.stdout = stdout.text.String()
	toolRunResult.stderr = stderr.text.String()
	switch {
	case stdout.text.Len() >= toolProgramPrintMost || stderr.text.Len() >= toolProgramPrintMost:
		err = fmt.Errorf("cx printed more than %d bytes and was stopped", toolProgramPrintMost)
	case ctx.Err() != nil:
		err = fmt.Errorf("cx ran longer than %s and was stopped", toolProgramTimeoutSeconds*time.Second)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		toolRunResult.exitCode = exitErr.ExitCode()
	} else if err != nil {
		toolRunResult.exitCode = -1
		toolRunResult.runError = err.Error()
	}
	return toolRunResult
}

// textCut keeps the first limit bytes of s, cut at a character boundary,
// and says how many it left out.
func textCut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s\n[%d more bytes not shown]", s[:cut], len(s)-cut)
}
