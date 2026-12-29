package agentserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	agenttrace "github.com/skycoin/skycoin-cx-agents/agenttrace-go"
	modelbackend "github.com/skycoin/skycoin-cx-agents/modelbackend-go"
)

// Replay and the determinism check (design 4.5 and 6). A replay never
// touches the sandbox: each turn runs from its start snapshot in a scratch
// folder, with ++host-calls=replay on the turn's tape and ++replay-file-writes=1, so the
// files the agent wrote are rebuilt and can be compared.

// replayTurn replays turn n of a run on executor in a scratch folder and
// returns the values the check compares and the answer it printed.
func (s *server) replayTurn(runRecord api.Run, n int, executor string) (api.CheckValues, string, error) {
	values := api.CheckValues{Executor: executor, Turn: n}
	start := time.Now()
	defer func() { values.Seconds = time.Since(start).Seconds() }()
	t := runRecord.Turns[n-1]
	tape, err := os.ReadFile(filepath.Join(s.runDir(runRecord.Identifier), fmt.Sprintf("turn-%d.tape", n)))
	if err != nil {
		return values, "", api.ErrorMake(api.CodeRunStateInvalid, "turn %d of run %s has no tape (mode %s)", n, runRecord.Identifier, runRecord.Mode)
	}
	scratch, err := os.MkdirTemp(filepath.Join(s.stateFolder, "scratch"), "replay-")
	if err != nil {
		return values, "", err
	}
	defer os.RemoveAll(scratch)
	spiffs := filepath.Join(scratch, "spiffs")
	if err := os.MkdirAll(spiffs, 0o700); err != nil {
		return values, "", err
	}
	if t.StartSnapshot != "" {
		tree, err := s.snapshotRead(t.StartSnapshot)
		if err != nil {
			return values, "", err
		}
		if err := s.treeWrite(spiffs, tree); err != nil {
			return values, "", err
		}
	}
	for _, folder := range agentFoldersNeeded[runRecord.Agent] {
		os.MkdirAll(filepath.Join(spiffs, folder), 0o700)
	}
	if containsString(s.agents[runRecord.Agent].Arguments, "replay-file-writes") {
		modelbackend.FileWriteTapeFoldersMake(tape, spiffs)
	}
	if err := os.WriteFile(filepath.Join(scratch, "tape.txt"), tape, 0o600); err != nil {
		return values, "", err
	}
	agent := s.agents[runRecord.Agent]
	args := []string{"--enable=file,net,osproc,clock", "--trace=trace.txt", s.agentFolder(runRecord.Agent), "++task=" + t.UserRequestText, "++host-calls=replay", "++recording-file=tape.txt"}
	if containsString(agent.Arguments, "replay-file-writes") {
		args = append(args, "++replay-file-writes=1")
	}
	if len(t.Images) > 0 {
		if err := modelbackend.ImageTapeCheck(tape, scratch); err != nil {
			return values, "", api.ErrorMake(api.CodeRunStateInvalid, "turn %d: the images differ from the recording: %v", n, err)
		}
		args = append(args, "++image-paths="+strings.Join(t.Images, ","))
	}
	if len(runRecord.CodeTools) > 0 {
		args = append(args, "++code-tools-enabled="+strings.Join(runRecord.CodeTools, ","))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(max(runRecord.WallSeconds, 60))*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if executor == api.ExecutorWasm {
		if s.cxWasm == "" {
			return values, "", api.ErrorMake(api.CodeRequestInvalid, "the server has no cx.wasm (give -cx-wasm or run make cx-wasm)")
		}
		cmd = exec.CommandContext(ctx, "sh", append([]string{filepath.Join(s.agentsDir, "microagents-cx.tools", "cx-wasm.sh")}, args...)...)
		cmd.Env = append(childEnvironment(), "CX_WASM="+s.cxWasm)
	} else {
		if s.cxPath == "" {
			return values, "", api.ErrorMake(api.CodeRequestInvalid, "replays need a cx binary, and this server has none (give -cx)")
		}
		cmd = exec.CommandContext(ctx, s.cxPath, append([]string{"--executor=" + executor}, args...)...)
		cmd.Env = childEnvironment()
	}
	cmd.Dir = scratch
	stdout := &outputCapped{limit: commandOutputMostBytes}
	stderr := &outputCapped{limit: commandOutputMostBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	runErr := cmd.Run()
	if runErr != nil && !commandExitErrorMatch(runErr) {
		return values, "", fmt.Errorf("replay of turn %d on %s: %v", n, executor, runErr)
	}
	values.ExitCode = cmd.ProcessState.ExitCode()
	values.StdoutHash = hashHex(stdout.text.Bytes())
	values.ReadThrough = true
	for _, line := range strings.Split(stdout.text.String()+"\n"+stderr.text.String(), "\n") {
		if strings.HasPrefix(line, "FATAL ") {
			values.ReadThrough = false
			values.FailureText = strings.TrimPrefix(line, "FATAL ")
			break
		}
	}
	entries, err := treeRead(spiffs)
	if err != nil {
		return values, "", err
	}
	values.TreeHash = hashHex(treeText(entries))
	if trace, err := os.ReadFile(filepath.Join(scratch, "trace.txt")); err == nil {
		if events, err := agenttrace.TextEventsRead(bytes.NewReader(trace)); err == nil {
			values.ChainHash = chainHash(events, func(e agenttrace.Event) string { return hashHex([]byte(e.ContentAfter)) })
		}
	}
	return values, strings.TrimSuffix(stdout.text.String(), "\n"), nil
}

// chainHash is the SHA-256 over the writes and deletes below spiffs/ of a
// turn, in order: op, path, code and the hash of the content after. Times
// are left out, they differ by nature, and so is a write that only creates
// an empty file, which a live turn does before an append and a replay with
// ++replay-file-writes does not. "" when a write has no hash.
func chainHash(events []agenttrace.Event, after func(agenttrace.Event) string) string {
	h := sha256.New()
	for _, e := range traceEventsKept(events) {
		switch e.Operation {
		case agenttrace.FileOperationWrite:
			hash := after(e)
			if hash == "" {
				return ""
			}
			if !e.BeforeFound && hash == emptyHash {
				continue
			}
			fmt.Fprintf(h, "write\t%s\t%d\t%s\n", e.Path, e.Code, hash)
		case agenttrace.FileOperationDelete:
			fmt.Fprintf(h, "delete\t%s\t%d\n", e.Path, e.Code)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// originalValues are the values of the recorded turns of a run.
func (s *server) originalValues(runRecord api.Run) ([]api.CheckValues, error) {
	events, err := s.eventsRead(runRecord.Identifier, eventsFilter{kinds: map[string]bool{agenttrace.KindFile: true}})
	if err != nil {
		return nil, err
	}
	var originals []api.CheckValues
	for _, t := range runRecord.Turns {
		stdout, err := os.ReadFile(filepath.Join(s.runDir(runRecord.Identifier), fmt.Sprintf("turn-%d.stdout.txt", t.TurnIndex)))
		if err != nil {
			return nil, err
		}
		var turnEvents []agenttrace.Event
		for _, e := range events {
			if e.Turn == t.TurnIndex {
				turnEvents = append(turnEvents, e)
			}
		}
		originals = append(originals, api.CheckValues{
			Executor:    "original",
			Turn:        t.TurnIndex,
			ExitCode:    t.ExitCode,
			StdoutHash:  hashHex(stdout),
			ReadThrough: true,
			TreeHash:    t.EndSnapshot,
			ChainHash:   chainHash(turnEvents, func(e agenttrace.Event) string { return e.AfterHash }),
			RecordHead:  t.RecordHead,
		})
	}
	return originals, nil
}

// valuesCompare marks got same as want and returns the first value that
// differs. A value the original does not have is not compared.
func valuesCompare(want api.CheckValues, got *api.CheckValues) *api.ReplayDiffer {
	differ := func(valueName, wantText, gotText string) *api.ReplayDiffer {
		return &api.ReplayDiffer{Code: api.CodeReplayDiverged, Turn: got.Turn, ValueName: valueName, Executor: got.Executor, Repeat: got.Repeat, Want: wantText, Got: gotText, FailureText: got.FailureText}
	}
	var first *api.ReplayDiffer
	switch {
	case !got.ReadThrough:
		first = differ("tape", "read through", "stopped")
	case got.ExitCode != want.ExitCode:
		first = differ("exit_code", strconv.Itoa(want.ExitCode), strconv.Itoa(got.ExitCode))
	case got.StdoutHash != want.StdoutHash:
		first = differ("stdout", want.StdoutHash, got.StdoutHash)
	case want.TreeHash != "" && got.TreeHash != want.TreeHash:
		first = differ("tree", want.TreeHash, got.TreeHash)
	case want.ChainHash != "" && got.ChainHash != want.ChainHash:
		first = differ("file_op_chain", want.ChainHash, got.ChainHash)
	case want.RecordHead != "" && got.RecordHead != want.RecordHead:
		first = differ("record_head", want.RecordHead, got.RecordHead)
	}
	got.Same = first == nil
	return first
}

func (s *server) executorCheck(executor string) error {
	switch executor {
	case api.ExecutorAuto, api.ExecutorOld, api.ExecutorVM:
		return nil
	case api.ExecutorWasm:
		if s.cxWasm == "" {
			return api.ErrorMake(api.CodeRequestInvalid, "the server has no cx.wasm (give -cx-wasm or run make cx-wasm)")
		}
		return nil
	}
	return api.ErrorMake(api.CodeRequestInvalid, "executor %q is not auto, old, vm or wasm", executor)
}

// replayable checks that a run can be replayed: it has whole turns with
// tapes and no turn in its process.
func replayable(runRecord api.Run) error {
	if api.RunActive(runRecord.State) {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, replay it when it is done", runRecord.Identifier, runRecord.State)
	}
	if runRecord.Mode == api.ModeLive {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s ran in live mode and has no tapes", runRecord.Identifier)
	}
	if len(runRecord.Turns) == 0 {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s has no turn", runRecord.Identifier)
	}
	return nil
}

func (s *server) runReplay(w http.ResponseWriter, r *http.Request) error {
	var request api.ReplayStart
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	s.mu.Lock()
	original := runCopy(found)
	s.mu.Unlock()
	if err := replayable(original); err != nil {
		return err
	}
	if original.Mode == api.ModeReplay {
		original.Identifier = original.ReplayOf
		if found, err = s.runFind(original.Identifier); err != nil {
			return err
		}
		s.mu.Lock()
		original = runCopy(found)
		s.mu.Unlock()
	}
	if request.Executor == "" {
		request.Executor = api.ExecutorAuto
	}
	if err := s.executorCheck(request.Executor); err != nil {
		return err
	}
	now := time.Now()
	runRecord := original
	if runRecord.Identifier, err = s.runIDMake(now); err != nil {
		return err
	}
	runRecord.Mode = api.ModeReplay
	runRecord.ReplayOf = original.Identifier
	runRecord.Executor = request.Executor
	runRecord.State = api.RunStateRunning
	runRecord.Reason = ""
	runRecord.Created, runRecord.Started, runRecord.Ended = now, now, time.Time{}
	runRecord.Turns = []api.Turn{}
	runRecord.Checks = []string{}
	runRecord.Totals = api.Totals{}
	runRecord.HistoryPruned = ""
	if err := os.MkdirAll(s.runDir(runRecord.Identifier), 0o700); err != nil {
		return err
	}
	replay := &run{record: runRecord, changed: make(chan struct{}), updated: now}
	s.mu.Lock()
	s.runs[runRecord.Identifier] = replay
	err = s.runSave(replay)
	answer := runCopy(replay)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	go s.replayRun(replay, original)
	return jsonWrite(w, http.StatusCreated, answer)
}

// replayRun replays every turn of original as the turns of replay.
func (s *server) replayRun(replay *run, original api.Run) {
	originals, err := s.originalValues(original)
	replayResult := &api.Replay{Same: err == nil}
	state := api.RunStateFinished
	for i, t := range original.Turns {
		if err != nil {
			break
		}
		start := time.Now()
		var values api.CheckValues
		var answer string
		values, answer, err = s.replayTurn(original, t.TurnIndex, replay.record.Executor)
		if err != nil {
			break
		}
		turn := api.Turn{TurnIndex: t.TurnIndex, UserRequestText: t.UserRequestText, Answer: answer, Start: start, End: time.Now(), ExitCode: values.ExitCode, EndSnapshot: values.TreeHash, TapeHash: t.TapeHash}
		// The tape answers each model round, so the replay has the rounds
		// and tool calls of the original and spends nothing.
		turn.Totals.Rounds, turn.Totals.ToolRuns = t.Totals.Rounds, t.Totals.ToolRuns
		turn.Totals.WallSeconds = turn.End.Sub(start).Seconds()
		first := valuesCompare(originals[i], &values)
		replayResult.Turns = append(replayResult.Turns, api.ReplayTurn{TurnIndex: t.TurnIndex, Same: values.Same, ExitCode: values.ExitCode, FailureText: values.FailureText})
		if first != nil && replayResult.First == nil {
			replayResult.First = first
			replayResult.Same = false
		}
		s.mu.Lock()
		replay.record.Turns = append(replay.record.Turns, turn)
		totalsAdd(&replay.record.Totals, turn.Totals)
		s.turnSave(replay.record.Identifier, turn)
		replay.changeSignal()
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		state = api.RunStateFailed
		replay.record.Reason = err.Error()
		replayResult.Same = false
	}
	replay.record.State = state
	replay.record.Ended = time.Now()
	replay.record.Replay = replayResult
	s.replaySave(replay.record.Identifier, replayResult)
	s.runSave(replay)
	replay.changeSignal()
}

// replaySave writes the result of a replay run to replay.txt.
func (s *server) replaySave(runIdentifier string, replayResult *api.Replay) error {
	record := settingsMake().set("same", strconv.FormatBool(replayResult.Same))
	for _, t := range replayResult.Turns {
		record.set("turn_"+strconv.Itoa(t.TurnIndex), fmt.Sprintf("%v %d %s", t.Same, t.ExitCode, t.FailureText))
	}
	if f := replayResult.First; f != nil {
		record.set("first_turn", strconv.Itoa(f.Turn)).set("first_value", f.ValueName).set("first_want", f.Want).set("first_got", f.Got).set("first_message", f.FailureText)
	}
	return settingsWrite(filepath.Join(s.runDir(runIdentifier), "replay.txt"), record)
}

// replayRead reads replay.txt of a replay run.
func (s *server) replayRead(runIdentifier string) *api.Replay {
	record, err := settingsRead(filepath.Join(s.runDir(runIdentifier), "replay.txt"))
	if err != nil {
		return nil
	}
	replayResult := &api.Replay{Same: record.getText("same") == "true"}
	for n := 1; ; n++ {
		text := record.getText("turn_" + strconv.Itoa(n))
		if text == "" {
			break
		}
		fields := strings.SplitN(text, " ", 3)
		exit, _ := strconv.Atoi(fields[1])
		turn := api.ReplayTurn{TurnIndex: n, Same: fields[0] == "true", ExitCode: exit}
		if len(fields) == 3 {
			turn.FailureText = fields[2]
		}
		replayResult.Turns = append(replayResult.Turns, turn)
	}
	if text := record.getText("first_turn"); text != "" {
		turn, _ := strconv.Atoi(text)
		replayResult.First = &api.ReplayDiffer{Code: api.CodeReplayDiverged, Turn: turn, ValueName: record.getText("first_value"), Want: record.getText("first_want"), Got: record.getText("first_got"), FailureText: record.getText("first_message")}
	}
	return replayResult
}

// checkIDMake names a check by time, as runs are named.
func checkIDMake(now time.Time) (string, error) {
	suffix, err := randomHex(2)
	if err != nil {
		return "", err
	}
	return "c-" + now.UTC().Format("20060102T150405") + "-" + suffix, nil
}

func (s *server) runCheck(w http.ResponseWriter, r *http.Request) error {
	var request api.CheckStart
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	s.mu.Lock()
	runRecord := runCopy(found)
	s.mu.Unlock()
	if err := replayable(runRecord); err != nil {
		return err
	}
	if runRecord.Mode == api.ModeReplay {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is a replay, check its original %s", runRecord.Identifier, runRecord.ReplayOf)
	}
	if len(request.Executors) == 0 {
		request.Executors = []string{api.ExecutorOld, api.ExecutorVM}
		if s.cxWasm != "" {
			request.Executors = append(request.Executors, api.ExecutorWasm)
		}
	}
	for _, executor := range request.Executors {
		if err := s.executorCheck(executor); err != nil {
			return err
		}
	}
	if request.Repeats == 0 {
		request.Repeats = 2
	}
	if request.Repeats < 1 || request.Repeats > 10 {
		return api.ErrorMake(api.CodeRequestInvalid, "repeats %d is not 1 to 10", request.Repeats)
	}
	now := time.Now()
	check := &api.Check{Run: runRecord.Identifier, State: api.CheckStateRunning, Executors: request.Executors, Repeats: request.Repeats, Created: now, Results: []api.CheckValues{}}
	if check.Identifier, err = checkIDMake(now); err != nil {
		return err
	}
	if check.Original, err = s.originalValues(runRecord); err != nil {
		return err
	}
	s.mu.Lock()
	s.checks[check.Identifier] = check
	found.record.Checks = append(found.record.Checks, check.Identifier)
	s.runSave(found)
	answer := *check
	s.mu.Unlock()
	if err := s.checkSave(check); err != nil {
		return err
	}
	go s.checkRun(check, runRecord)
	return jsonWrite(w, http.StatusCreated, answer)
}

// checkRun replays every turn on every executor, repeats times, and
// compares each with the original.
func (s *server) checkRun(check *api.Check, runRecord api.Run) {
	var failure error
	for _, executor := range check.Executors {
		for repeat := 1; repeat <= check.Repeats && failure == nil; repeat++ {
			for i, t := range runRecord.Turns {
				values, _, err := s.replayTurn(runRecord, t.TurnIndex, executor)
				if err != nil {
					failure = err
					break
				}
				values.Repeat = repeat
				first := valuesCompare(check.Original[i], &values)
				s.mu.Lock()
				check.Results = append(check.Results, values)
				if first != nil && check.First == nil {
					check.First = first
				}
				s.mu.Unlock()
			}
		}
	}
	s.mu.Lock()
	check.Ended = time.Now()
	check.State = api.CheckStateDone
	check.Verdict = api.VerdictSame
	if check.First != nil {
		check.Verdict = api.VerdictDiffers
	}
	if failure != nil {
		check.State = api.CheckStateFailed
		check.Verdict = api.VerdictDiffers
		if check.First == nil {
			check.First = &api.ReplayDiffer{Code: api.CodeReplayDiverged, ValueName: "replay", FailureText: failure.Error()}
		}
	}
	s.mu.Unlock()
	s.checkSave(check)
}

// checkSave writes DATA/checks/CHECK.txt: the settings, then one tab
// separated line per value set.
func (s *server) checkSave(check *api.Check) error {
	s.mu.Lock()
	record := settingsMake().
		set("id", check.Identifier).
		set("run", check.Run).
		set("state", check.State).
		set("executors", strings.Join(check.Executors, ",")).
		setInt("repeats", int64(check.Repeats)).
		set("verdict", check.Verdict).
		setTime("created", check.Created).
		setTime("ended", check.Ended)
	if f := check.First; f != nil {
		record.setInt("first_turn", int64(f.Turn)).set("first_value", f.ValueName).set("first_executor", f.Executor).
			setInt("first_repeat", int64(f.Repeat)).set("first_want", f.Want).set("first_got", f.Got).set("first_message", f.FailureText)
	}
	var lines bytes.Buffer
	for _, group := range [][]api.CheckValues{check.Original, check.Results} {
		for _, v := range group {
			fmt.Fprintf(&lines, "%s\t%d\t%d\t%d\t%s\t%v\t%s\t%s\t%s\t%v\t%s\t%f\n", v.Executor, v.Repeat, v.Turn, v.ExitCode, v.StdoutHash, v.ReadThrough, v.TreeHash, v.ChainHash, v.RecordHead, v.Same, agenttrace.TapeEscape(v.FailureText), v.Seconds)
		}
	}
	s.mu.Unlock()
	content := append(record.bytes(), '\n')
	content = append(content, lines.Bytes()...)
	return fileWriteAtomic(filepath.Join(s.stateFolder, "checks", check.Identifier+".txt"), content)
}

func (s *server) checkRead(checkIdentifier string) (*api.Check, error) {
	content, err := os.ReadFile(filepath.Join(s.stateFolder, "checks", checkIdentifier+".txt"))
	if errors.Is(err, os.ErrNotExist) || strings.ContainsAny(checkIdentifier, "/\\.") {
		return nil, api.ErrorMake(api.CodeCheckNotFound, "no check %q", checkIdentifier)
	}
	if err != nil {
		return nil, err
	}
	header, body, _ := bytes.Cut(content, []byte("\n\n"))
	record, err := settingsParse(header)
	if err != nil {
		return nil, err
	}
	check := &api.Check{Identifier: checkIdentifier, Run: record.getText("run"), State: record.getText("state"), Executors: listSplit(record.getText("executors")), Repeats: int(record.getInt("repeats")),
		Verdict: record.getText("verdict"), Created: record.getTime("created"), Ended: record.getTime("ended"), Results: []api.CheckValues{}}
	if record.getText("first_value") != "" {
		check.First = &api.ReplayDiffer{Code: api.CodeReplayDiverged, Turn: int(record.getInt("first_turn")), ValueName: record.getText("first_value"), Executor: record.getText("first_executor"),
			Repeat: int(record.getInt("first_repeat")), Want: record.getText("first_want"), Got: record.getText("first_got"), FailureText: record.getText("first_message")}
	}
	for _, line := range strings.Split(string(body), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 12 {
			continue
		}
		repeat, _ := strconv.Atoi(f[1])
		turn, _ := strconv.Atoi(f[2])
		exit, _ := strconv.Atoi(f[3])
		seconds, _ := strconv.ParseFloat(f[11], 64)
		v := api.CheckValues{Executor: f[0], Repeat: repeat, Turn: turn, ExitCode: exit, StdoutHash: f[4], ReadThrough: f[5] == "true", TreeHash: f[6], ChainHash: f[7], RecordHead: f[8], Same: f[9] == "true", FailureText: agenttrace.TapeUnescape(f[10]), Seconds: seconds}
		if v.Executor == "original" {
			check.Original = append(check.Original, v)
		} else {
			check.Results = append(check.Results, v)
		}
	}
	return check, nil
}

func (s *server) checkShow(w http.ResponseWriter, r *http.Request) error {
	checkIdentifier := r.PathValue("check")
	s.mu.Lock()
	live := s.checks[checkIdentifier]
	var answer api.Check
	if live != nil {
		answer = *live
		answer.Results = append([]api.CheckValues{}, live.Results...)
	}
	s.mu.Unlock()
	if live == nil {
		found, err := s.checkRead(checkIdentifier)
		if err != nil {
			return err
		}
		answer = *found
	}
	return jsonWrite(w, http.StatusOK, answer)
}

// emptyHash is the SHA-256 of no bytes.
var emptyHash = hashHex(nil)
