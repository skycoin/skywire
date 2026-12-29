package agentserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// turnLive is the live state of a turn whose cx process runs.
type turnLive struct {
	turnIndex int
	// cancel ends the turn's program, nil until it starts.
	cancel context.CancelFunc
	// totals sum the model rounds and tool runs of the turn so far.
	totals api.Totals
	// interrupt is why the server ended the process, "" when it ended on
	// its own: stop, hold_limit, server_stop or wall_limit.
	interrupt string
	// done is closed when the turn has ended and the run is saved.
	done chan struct{}
	// startSnapshot is the snapshot of spiffs/ before the turn.
	startSnapshot string
	// clockFile says the turn has a clock values file.
	clockFile bool
	// resume runs the turn with ++host-calls=resume on the tape it left at a
	// checkpoint (T58j), so it needs no cache.
	resume bool
}

// commandOutputMostBytes caps what a turn's process may print on each stream.
const commandOutputMostBytes = 4 << 20

// outputCapped keeps the first limit bytes written to it.
type outputCapped struct {
	text  bytes.Buffer
	limit int
}

func (o *outputCapped) Write(p []byte) (int, error) {
	if room := o.limit - o.text.Len(); room > 0 {
		o.text.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// environmentAllowed are the only variables a child process gets, so no
// key or other secret of the server's environment reaches it.
var environmentAllowed = []string{"PATH", "HOME", "LANG", "TMPDIR"}

func childEnvironment() []string {
	var env []string
	for _, variableName := range environmentAllowed {
		if variableValue, found := os.LookupEnv(variableName); found {
			env = append(env, variableName+"="+variableValue)
		}
	}
	return env
}

// runLiveDir is the run's folder inside the sandbox folder, relative to
// it. The agent's file tools only take /spiffs/ paths, so no tool of the
// agent can reach it.
func runLiveDir(runIdentifier string) string {
	return ".agent-run/" + runIdentifier
}

// turnBeginLocked adds turn n to the run, makes its run token and marks the
// run running. The caller has taken the sandbox slot.
func (s *server) turnBeginLocked(r *run, userRequestText string, images []string) (int, error) {
	n := len(r.record.Turns) + 1
	t := api.Turn{TurnIndex: n, UserRequestText: userRequestText, Images: images, Start: time.Now()}
	r.record.Turns = append(r.record.Turns, t)
	return n, s.turnPrepareLocked(r, n, r.record.Clock)
}

// turnRerunLocked makes turn n of a checkpointed run run again from its
// start, with the same message and arguments. With no clock of its own the
// rerun reads the second the turn first started (question 11), so its
// model requests match the cached ones.
func (s *server) turnRerunLocked(r *run, n int) error {
	t := &r.record.Turns[n-1]
	partial, err := os.ReadFile(filepath.Join(s.runDir(r.record.Identifier), fmt.Sprintf("turn-%d.interrupted.tape", n)))
	resume := err == nil && r.record.Mode == api.ModeRecord
	clock := r.record.Clock
	if len(clock) == 0 && !resume {
		clock = []int64{t.Start.Unix()}
	}
	*t = api.Turn{TurnIndex: n, UserRequestText: t.UserRequestText, Images: t.Images, Start: time.Now(), StartSnapshot: t.StartSnapshot}
	if err := s.turnPrepareLocked(r, n, clock); err != nil {
		return err
	}
	if resume {
		liveDir := filepath.Join(s.sandboxFolder(r.record.Sandbox), runLiveDir(r.record.Identifier))
		if err := os.WriteFile(filepath.Join(liveDir, fmt.Sprintf("turn-%d.tape", n)), partial, 0o600); err != nil {
			return err
		}
		r.turn.resume = true
	}
	return nil
}

// turnPrepareLocked writes the run token and the clock values of turn n
// and marks the run running. On an error it frees the sandbox slot.
func (s *server) turnPrepareLocked(r *run, n int, clock []int64) error {
	fail := func(err error) error {
		s.runSlotFreeLocked(r.record.Sandbox)
		return err
	}
	token, err := randomHex(32)
	if err != nil {
		return fail(err)
	}
	liveDir := filepath.Join(s.sandboxFolder(r.record.Sandbox), runLiveDir(r.record.Identifier))
	if err := os.MkdirAll(liveDir, 0o700); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(liveDir, "client.token"), []byte(token), 0o600); err != nil {
		return fail(err)
	}
	if len(clock) > 0 {
		text := strings.ReplaceAll(int64sJoin(clock), ",", "\n") + "\n"
		if err := os.WriteFile(filepath.Join(liveDir, fmt.Sprintf("turn-%d.clock", n)), []byte(text), 0o600); err != nil {
			return fail(err)
		}
	}
	r.record.State = api.RunStateRunning
	r.record.Reason = ""
	r.record.Boundary = ""
	if r.record.Started.IsZero() {
		r.record.Started = r.record.Turns[n-1].Start
	}
	r.token = token
	r.pauseAsked = false
	r.stopAsked = false
	r.turn = &turnLive{turnIndex: n, done: make(chan struct{}), clockFile: len(clock) > 0}
	r.changeSignal()
	if err := s.turnSave(r.record.Identifier, r.record.Turns[n-1]); err != nil {
		return err
	}
	return s.runSave(r)
}

// turnClientCommand is the ++host-client-command of a run: this program in
// client mode, which calls the server back with the run token.
func (s *server) turnClientCommand(run api.Run) string {
	return fmt.Sprintf("'%s' client -server http://%s -run %s -token-file %s/client.token", s.clientBinary, s.listen, run.Identifier, runLiveDir(run.Identifier))
}

// turnArguments are the cx arguments of turn n of a record or live run.
func (s *server) turnArguments(runRecord api.Run, n int, clockFile, resume bool) []string {
	mode := runRecord.Mode
	if resume {
		mode = "resume"
	}
	liveDir := runLiveDir(runRecord.Identifier)
	client := s.turnClientCommand(runRecord)
	args := []string{
		"--sandbox=" + s.sandboxFolder(runRecord.Sandbox),
		"--executor=" + runRecord.Executor,
		fmt.Sprintf("--trace=%s/turn-%d.cxtrace", liveDir, n),
		s.agentFolder(runRecord.Agent),
		"++task=" + runRecord.Turns[n-1].UserRequestText,
		"++host-calls=" + mode,
		"++model-backend-url=" + api.BackendURLName,
		"++host-client-command=" + client,
	}
	args = append(s.cxProfileArguments(runRecord, liveDir, n), args...)
	if images := runRecord.Turns[n-1].Images; len(images) > 0 {
		args = append(args, "++image-paths="+strings.Join(images, ","))
	}
	if runRecord.Mode == api.ModeRecord {
		args = append(args, fmt.Sprintf("++recording-file=%s/turn-%d.tape", liveDir, n), "++recording-stream=1")
	}
	if clockFile {
		args = append(args, fmt.Sprintf("++clock-override-file=%s/turn-%d.clock", liveDir, n))
	}
	if len(runRecord.CodeTools) > 0 {
		args = append(args, "++code-tools-enabled="+strings.Join(runRecord.CodeTools, ","), "++code-tool-command="+client+" tool")
	}
	return args
}

// turnRun runs the process of turn n and records its end. It runs in its
// own goroutine and frees the sandbox when the turn ends.
func (s *server) turnRun(r *run, n int) {
	s.mu.Lock()
	runRecord := runCopy(r)
	live := r.turn
	s.mu.Unlock()
	folder := s.sandboxFolder(runRecord.Sandbox)
	foldersErr := s.agentFoldersMake(runRecord.Sandbox, runRecord.Agent)
	startSnapshot, snapshotErr := s.historyTurnStart(runRecord)
	if snapshotErr == nil {
		snapshotErr = s.turnFoldersStart(runRecord, n)
	}
	if snapshotErr == nil {
		snapshotErr = foldersErr
	}
	stdout := &outputCapped{limit: commandOutputMostBytes}
	stderr := &outputCapped{limit: commandOutputMostBytes}
	program := turnProgram{
		arguments:     s.turnArguments(runRecord, n, live.clockFile, live.resume),
		folder:        folder,
		stdout:        stdout,
		stderr:        stderr,
		clientCommand: s.turnClientCommand(runRecord),
		clientAnswer: func(ctx context.Context, directory string, operationWords []string) ([]byte, int32) {
			return s.runClientCommandAnswer(ctx, r, directory, operationWords)
		},
	}
	s.stateEvent(r, "turn_start", fmt.Sprintf("turn %d", n))
	traceKeep := s.historyLevel(runRecord.Sandbox) == api.HistoryOperations
	follower := &traceFollower{path: filepath.Join(folder, runLiveDir(runRecord.Identifier), fmt.Sprintf("turn-%d.cxtrace", n))}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	end := turnProgramEnd{exitCode: -1}
	if snapshotErr != nil {
		end.err = snapshotErr
	} else {
		s.mu.Lock()
		live.cancel = cancel
		live.startSnapshot = startSnapshot
		if live.interrupt != "" {
			end.err = errors.New("ended before it started")
		}
		s.mu.Unlock()
	}
	if end.err == nil {
		wall := time.AfterFunc(time.Duration(runRecord.WallSeconds)*time.Second, func() {
			s.turnInterrupt(r, api.ReasonWallLimit)
		})
		pollDone := make(chan struct{})
		pollEnded := make(chan struct{})
		go func() {
			defer close(pollEnded)
			for {
				select {
				case <-pollDone:
					return
				case <-time.After(200 * time.Millisecond):
				}
				s.fileEventsWrite(r, follower.traceRead(false), traceKeep)
			}
		}()
		end = s.turnRunner.turnProgramRun(ctx, program)
		wall.Stop()
		close(pollDone)
		<-pollEnded
		s.fileEventsWrite(r, follower.traceRead(true), traceKeep)
	}
	s.turnEnd(r, n, end, stdout.text.Bytes(), stderr.text.Bytes())
}

// turnInterrupt ends the program of the run's turn for reason.
func (s *server) turnInterrupt(r *run, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.turn == nil || r.turn.interrupt != "" {
		return
	}
	r.turn.interrupt = reason
	if r.turn.cancel != nil {
		r.turn.cancel()
	}
	s.holdRelease(r)
}

// turnEnd records the end of turn n: exit code, answer, tape, snapshots
// and totals, and moves the run to its next state.
func (s *server) turnEnd(r *run, n int, end turnProgramEnd, stdout, stderr []byte) {
	s.mu.Lock()
	runRecord := runCopy(r)
	live := r.turn
	interrupt := live.interrupt
	s.mu.Unlock()
	if l, err := s.runLogOpen(r); err == nil {
		s.eventsWrite(r, l.tracer.ExchangeFinish()...)
	}
	dir := s.runDir(runRecord.Identifier)
	folder := s.sandboxFolder(runRecord.Sandbox)
	liveDir := filepath.Join(folder, runLiveDir(runRecord.Identifier))
	t := runRecord.Turns[n-1]
	t.End = time.Now()
	t.ExitCode = end.exitCode
	t.Answer = strings.TrimSuffix(string(stdout), "\n")
	os.WriteFile(filepath.Join(dir, fmt.Sprintf("turn-%d.stdout.txt", n)), stdout, 0o600)
	if end.err != nil && !commandExitErrorMatch(end.err) {
		stderr = append(stderr, []byte("agent-server: "+end.err.Error()+"\n")...)
	}
	os.WriteFile(filepath.Join(dir, fmt.Sprintf("turn-%d.stderr.txt", n)), stderr, 0o600)
	suffix := ""
	if interrupt != "" {
		t.Interrupted = true
		suffix = ".interrupted"
	}
	if tape, err := os.ReadFile(filepath.Join(liveDir, fmt.Sprintf("turn-%d.tape", n))); err == nil {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("turn-%d%s.tape", n, suffix)), tape, 0o600)
		if interrupt == "" {
			t.TapeHash = hashHex(tape)
		}
	}
	s.turnFilesCollect(runRecord, n, liveDir, suffix)
	os.RemoveAll(liveDir)
	os.Remove(filepath.Join(folder, "net-request.json"))
	os.Remove(filepath.Join(folder, "tool-input.json"))
	os.Remove(filepath.Join(folder, "folder-path.txt"))
	t.RecordHead = recordHeadRead(filepath.Join(dir, fmt.Sprintf("turn-%d%s.cxrecord", n, suffix)))
	t.StartSnapshot = live.startSnapshot
	foldersErr := s.turnFoldersEnd(runRecord, n)
	if interrupt != "" && live.startSnapshot != "" {
		if err := s.snapshotRestore(runRecord.Sandbox, live.startSnapshot); err != nil {
			stderr = append(stderr, []byte("agent-server: restore of the turn start: "+err.Error()+"\n")...)
		}
	}
	if interrupt != "" && foldersErr == nil {
		s.turnFoldersMadeRemove(runRecord, n, func(string) bool { return true })
		os.Remove(s.turnFoldersMadePath(runRecord.Identifier, n))
	}
	if interrupt == "" {
		t.EndSnapshot, _ = s.historyTurnEnd(runRecord, n, live.startSnapshot)
	}
	s.stateEvent(r, "turn_end", fmt.Sprintf("turn %d exit %d", n, t.ExitCode))
	defer s.runLogClose(runRecord.Identifier)
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Totals = live.totals
	t.Totals.WallSeconds = t.End.Sub(t.Start).Seconds()
	r.record.Turns[n-1] = t
	totalsAdd(&r.record.Totals, t.Totals)
	r.record.Boundary = ""
	switch {
	case interrupt == api.ReasonHoldLimit || interrupt == api.ReasonServerStop:
		r.record.State = api.RunStateCheckpointed
		r.record.Reason = interrupt
	case interrupt == api.ReasonUser:
		r.record.State = api.RunStateStopped
		r.record.Reason = api.ReasonUser
	case r.stopAsked:
		r.record.State = api.RunStateStopped
		r.record.Reason = api.ReasonUser
	case interrupt == api.ReasonWallLimit:
		r.record.State = api.RunStateFailed
		r.record.Reason = api.ReasonWallLimit
	case t.ExitCode == 0 || t.ExitCode == 1:
		r.record.State = api.RunStateIdle
		r.record.Reason = ""
	default:
		r.record.State = api.RunStateFailed
		r.record.Reason = api.ReasonTurnFailed
	}
	r.record.Ended = t.End
	r.token = ""
	r.turn = nil
	s.runSlotFreeLocked(runRecord.Sandbox)
	s.turnSave(runRecord.Identifier, t)
	s.runSave(r)
	r.changeSignal()
	close(live.done)
}

func commandExitErrorMatch(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit)
}

// turnFilesCollect keeps the cx trace of a turn beside the run, and the
// tape of an interrupted turn, which ++recording-stream wrote up to the point it
// ended, for a resume.
func (s *server) turnFilesCollect(runRecord api.Run, n int, liveDir, suffix string) {
	keep := []string{"cxtrace", "cxrecord"}
	if suffix != "" {
		keep = append(keep, "tape")
	}
	for _, kind := range keep {
		target := filepath.Join(s.runDir(runRecord.Identifier), fmt.Sprintf("turn-%d%s.%s", n, suffix, kind))
		if content, err := os.ReadFile(filepath.Join(liveDir, fmt.Sprintf("turn-%d.%s", n, kind))); err == nil {
			os.WriteFile(target, content, 0o600)
		}
	}
}
