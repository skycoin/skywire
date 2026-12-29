package agentserver

import (
	"bufio"
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	agenttrace "github.com/skycoin/skycoin-cx-agents/agenttrace-go"
)

// File history (design 4). Level snapshots keeps a snapshot of spiffs/
// before and after each turn and each user change; level operations also
// keeps the bytes after each file write of the cx trace, so the folder can
// go back to before any single op. Level off keeps nothing at all.

const objectAbsent = "absent"

// fileOp is one line of DATA/runs/RUN/fileops.txt: an op of the agent on a
// file below spiffs/ and the whole state of the file after it.
type fileOp struct {
	seq    int
	turn   int
	op     string
	path   string
	before string
	after  string
}

func (op fileOp) line() string {
	return fmt.Sprintf("%d\t%d\t%s\t%s\t%s\t%s\n", op.seq, op.turn, op.op, op.path, op.before, op.after)
}

func (s *server) fileOpsPath(runIdentifier string) string {
	return filepath.Join(s.runDir(runIdentifier), "fileops.txt")
}

func (s *server) fileOpsRead(runIdentifier string) ([]fileOp, error) {
	content, err := os.ReadFile(s.fileOpsPath(runIdentifier))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ops []fileOp
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "\t")
		if len(fields) != 6 {
			continue
		}
		seq, _ := strconv.Atoi(fields[0])
		turn, _ := strconv.Atoi(fields[1])
		ops = append(ops, fileOp{seq: seq, turn: turn, op: fields[2], path: fields[3], before: fields[4], after: fields[5]})
	}
	sort.SliceStable(ops, func(i, j int) bool { return ops[i].seq < ops[j].seq })
	return ops, scanner.Err()
}

func (s *server) fileOpsAppend(runIdentifier string, ops []fileOp) error {
	if len(ops) == 0 {
		return nil
	}
	file, err := os.OpenFile(s.fileOpsPath(runIdentifier), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	for _, op := range ops {
		if _, err := file.WriteString(op.line()); err != nil {
			return err
		}
	}
	return nil
}

// fileOpsRecord adds the writes and deletes of the turn's file events,
// with their sequence numbers in the log, to the run's file ops.
func (s *server) fileOpsRecord(r *run, events []agenttrace.Event) {
	var ops []fileOp
	for _, e := range events {
		if e.Code != 0 {
			continue
		}
		path := strings.TrimPrefix(e.Path, "spiffs/")
		switch e.Operation {
		case agenttrace.FileOperationWrite:
			if e.AfterHash == "" {
				continue
			}
			before := objectAbsent
			if e.BeforeFound {
				before = e.BeforeHash
			}
			ops = append(ops, fileOp{seq: e.Sequence, turn: e.Turn, op: "write", path: path, before: before, after: e.AfterHash})
		case agenttrace.FileOperationDelete:
			ops = append(ops, fileOp{seq: e.Sequence, turn: e.Turn, op: "delete", path: path, before: "", after: objectAbsent})
		}
	}
	s.fileOpsAppend(r.record.Identifier, ops)
}

// historyLevel is the history setting of a sandbox.
func (s *server) historyLevel(sandbox string) string {
	found, err := s.sandboxSettingsRead(sandbox)
	if err != nil {
		return api.HistoryOff
	}
	return found.getText("history")
}

// historyAppend writes one line of the sandbox history: time, source and
// the snapshots before and after the change.
func (s *server) historyAppend(sandbox, source, before, after string) error {
	file, err := os.OpenFile(filepath.Join(s.sandboxDir(sandbox), "history.txt"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = fmt.Fprintf(file, "%s\t%s\t%s\t%s\n", time.Now().UTC().Format(time.RFC3339Nano), source, before, after)
	return err
}

// historyTurnStart takes the snapshot of spiffs/ before a turn. History
// off takes none, so a checkpoint of it cannot put the folder back.
func (s *server) historyTurnStart(runRecord api.Run) (string, error) {
	if s.historyLevel(runRecord.Sandbox) == api.HistoryOff {
		return "", nil
	}
	return s.snapshotTake(runRecord.Sandbox)
}

// historyTurnEnd takes the snapshot of spiffs/ after turn n. With level
// operations, a change the cx trace did not show (a process writing into
// spiffs/) becomes an untraced op at the end of the turn, so revert before
// any op stays exact.
func (s *server) historyTurnEnd(runRecord api.Run, n int, startSnapshot string) (string, error) {
	level := s.historyLevel(runRecord.Sandbox)
	if level == api.HistoryOff {
		return "", nil
	}
	end, err := s.snapshotTake(runRecord.Sandbox)
	if err != nil {
		return "", err
	}
	s.historyAppend(runRecord.Sandbox, fmt.Sprintf("run %s turn %d", runRecord.Identifier, n), startSnapshot, end)
	if level == api.HistoryOperations && startSnapshot != "" {
		predicted, err := s.treeAtOp(runRecord.Identifier, n, startSnapshot, -1)
		if err == nil {
			ended, err := s.snapshotRead(end)
			if err == nil {
				seq := 0
				if events, err := s.eventsRead(runRecord.Identifier, eventsFilter{}); err == nil && len(events) > 0 {
					seq = events[len(events)-1].Sequence
				}
				var untraced []fileOp
				for _, change := range treeChanges(predicted, ended) {
					untraced = append(untraced, fileOp{seq: seq, turn: n, op: "untraced", path: change.path, before: change.before, after: change.after})
				}
				s.fileOpsAppend(runRecord.Identifier, untraced)
			}
		}
	}
	s.historyPrune(runRecord.Sandbox)
	return end, nil
}

// treeChange is one file that differs between two trees.
type treeChange struct {
	path, before, after string
}

// treeChanges lists the files that differ, with their hash in each tree or
// "absent".
func treeChanges(from, to []treeEntry) []treeChange {
	before := map[string]string{}
	for _, e := range from {
		before[e.path] = e.hash
	}
	after := map[string]string{}
	for _, e := range to {
		after[e.path] = e.hash
	}
	var changes []treeChange
	for _, e := range to {
		if old, found := before[e.path]; !found || old != e.hash {
			if !found {
				old = objectAbsent
			}
			changes = append(changes, treeChange{e.path, old, e.hash})
		}
	}
	for _, e := range from {
		if _, found := after[e.path]; !found {
			changes = append(changes, treeChange{e.path, e.hash, objectAbsent})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].path < changes[j].path })
	return changes
}

// treeAtOp is the tree of turn n before op seq: its start snapshot with the
// state after each op of the turn before seq. seq -1 applies every op.
func (s *server) treeAtOp(runIdentifier string, n int, startSnapshot string, seq int) ([]treeEntry, error) {
	entries, err := s.snapshotRead(startSnapshot)
	if err != nil {
		return nil, err
	}
	ops, err := s.fileOpsRead(runIdentifier)
	if err != nil {
		return nil, err
	}
	files := map[string]treeEntry{}
	for _, e := range entries {
		files[e.path] = e
	}
	for _, op := range ops {
		if op.turn != n || (seq >= 0 && op.seq >= seq) {
			continue
		}
		if op.after == objectAbsent {
			delete(files, op.path)
			continue
		}
		objectFileStat, err := os.Stat(s.objectPath(op.after))
		if err != nil {
			return nil, fmt.Errorf("op %d: object %s: %w", op.seq, op.after, err)
		}
		files[op.path] = treeEntry{path: op.path, bytes: objectFileStat.Size(), hash: op.after}
	}
	var tree []treeEntry
	for _, e := range files {
		tree = append(tree, e)
	}
	sort.Slice(tree, func(i, j int) bool { return tree[i].path < tree[j].path })
	return tree, nil
}

// sandboxUserChange makes a change to an idle sandbox through the API and
// records it in the history as a user change.
func (s *server) sandboxUserChange(sandboxName string, change func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.sandboxRuns[sandboxName]; run != "" {
		return api.ErrorMake(api.CodeSandboxBusy, "sandbox %q has the active run %s", sandboxName, run)
	}
	if s.historyLevel(sandboxName) == api.HistoryOff {
		return change()
	}
	before, err := s.snapshotTake(sandboxName)
	if err != nil {
		return err
	}
	if err := change(); err != nil {
		return err
	}
	after, err := s.snapshotTake(sandboxName)
	if err != nil {
		return err
	}
	if before != after {
		return s.historyAppend(sandboxName, "user", before, after)
	}
	return nil
}

// historyNeeded refuses a diff or revert of a run whose history is not kept.
func (s *server) historyNeeded(runRecord api.Run, ops bool) error {
	if runRecord.HistoryPruned == "operations" && ops || runRecord.HistoryPruned == "snapshots" {
		return api.ErrorMake(api.CodeHistoryOff, "the history of run %s was pruned (%s) to keep the sandbox under its cap", runRecord.Identifier, runRecord.HistoryPruned)
	}
	for _, t := range runRecord.Turns {
		if t.StartSnapshot == "" {
			return api.ErrorMake(api.CodeHistoryOff, "run %s keeps no file history (its sandbox history is off)", runRecord.Identifier)
		}
	}
	return nil
}

// textBinary says whether content is shown as a hash and size, not lines.
func textBinary(content []byte) bool {
	return bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content)
}

// fileDiff is the unified diff of one file between two object hashes.
func (s *server) fileDiff(path, before, after string) (string, error) {
	read := func(hash string) ([]byte, error) {
		if hash == objectAbsent || hash == "" {
			return nil, nil
		}
		return s.objectRead(hash)
	}
	old, err := read(before)
	if err != nil {
		return "", err
	}
	updated, err := read(after)
	if err != nil {
		return "", err
	}
	from, to := "a/"+path, "b/"+path
	if before == objectAbsent {
		from = "/dev/null"
	}
	if after == objectAbsent {
		to = "/dev/null"
	}
	header := fmt.Sprintf("diff --agent-server %s\n# before %s\n# after %s\n--- %s\n+++ %s\n", path, before, after, from, to)
	if textBinary(old) || textBinary(updated) {
		return header + fmt.Sprintf("Binary files differ: %d bytes before, %d bytes after\n", len(old), len(updated)), nil
	}
	return header + agenttrace.Delta(string(old), string(updated)), nil
}

func (s *server) runOperationDiff(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	s.mu.Lock()
	runRecord := runCopy(found)
	s.mu.Unlock()
	event, err := s.eventFind(runRecord.Identifier, r.PathValue("seq"))
	if err != nil {
		return err
	}
	if event.Kind != agenttrace.KindFile {
		return api.ErrorMake(api.CodeRequestInvalid, "operation %d is a %s event, not a file op", event.Sequence, event.Kind)
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	path := strings.TrimPrefix(event.Path, "spiffs/")
	if event.AfterHash != "" && runRecord.HistoryPruned == "" {
		before := objectAbsent
		if event.BeforeFound {
			before = event.BeforeHash
		}
		diff, err := s.fileDiff(path, before, event.AfterHash)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(w, diff)
		return err
	}
	if event.Delta != "" {
		_, err = fmt.Fprintf(w, "--- a/%s\n+++ b/%s\n%s", path, path, event.Delta)
		return err
	}
	return api.ErrorMake(api.CodeHistoryOff, "operation %d has no delta and its versions are not kept", event.Sequence)
}

// runSnapshots are the snapshots a run diff compares: the start of the run
// or turn n, and its end, or "" for the folder now.
func (s *server) runSnapshots(runRecord api.Run, n int) (string, string, error) {
	if len(runRecord.Turns) == 0 {
		return "", "", api.ErrorMake(api.CodeRunStateInvalid, "run %s has no turn", runRecord.Identifier)
	}
	first, last := runRecord.Turns[0], runRecord.Turns[len(runRecord.Turns)-1]
	if n > 0 {
		if n > len(runRecord.Turns) {
			return "", "", api.ErrorMake(api.CodeRequestInvalid, "run %s has %d turns", runRecord.Identifier, len(runRecord.Turns))
		}
		first, last = runRecord.Turns[n-1], runRecord.Turns[n-1]
	}
	if api.RunActive(runRecord.State) && last.End.IsZero() {
		return first.StartSnapshot, "", nil
	}
	end := last.EndSnapshot
	if end == "" {
		end = last.StartSnapshot
	}
	return first.StartSnapshot, end, nil
}

func (s *server) runDiff(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	s.mu.Lock()
	runRecord := runCopy(found)
	s.mu.Unlock()
	if err := s.historyNeeded(runRecord, false); err != nil {
		return err
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("turn"))
	from, to, err := s.runSnapshots(runRecord, n)
	if err != nil {
		return err
	}
	fromTree, err := s.snapshotRead(from)
	if err != nil {
		return err
	}
	var toTree []treeEntry
	if to == "" {
		if to, err = s.snapshotTake(runRecord.Sandbox); err != nil {
			return err
		}
	}
	if toTree, err = s.snapshotRead(to); err != nil {
		return err
	}
	filter, err := pathFilterParse(r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	for _, change := range treeChanges(fromTree, toTree) {
		if !filter(change.path) {
			continue
		}
		diff, err := s.fileDiff(change.path, change.before, change.after)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprint(w, diff); err != nil {
			return nil
		}
	}
	return nil
}

// pathFilterParse is a path or folder below spiffs/, "" for every path.
func pathFilterParse(text string) (func(string) bool, error) {
	if text == "" {
		return func(string) bool { return true }, nil
	}
	clean, err := pathClean(text)
	if err != nil {
		return nil, err
	}
	return func(path string) bool { return path == clean || strings.HasPrefix(path, clean+"/") || clean == "." }, nil
}

// revertTarget is the tree a revert writes back and what it names.
func (s *server) revertTarget(runRecord api.Run, before string) ([]treeEntry, string, error) {
	switch {
	case before == "run":
		if err := s.historyNeeded(runRecord, false); err != nil {
			return nil, "", err
		}
		tree, err := s.snapshotRead(runRecord.Turns[0].StartSnapshot)
		return tree, "run " + runRecord.Identifier, err
	case strings.HasPrefix(before, "turn:"):
		if err := s.historyNeeded(runRecord, false); err != nil {
			return nil, "", err
		}
		n, err := strconv.Atoi(strings.TrimPrefix(before, "turn:"))
		if err != nil || n < 1 || n > len(runRecord.Turns) {
			return nil, "", api.ErrorMake(api.CodeRequestInvalid, "before %q names no turn of the run", before)
		}
		tree, err := s.snapshotRead(runRecord.Turns[n-1].StartSnapshot)
		return tree, fmt.Sprintf("run %s turn %d", runRecord.Identifier, n), err
	case strings.HasPrefix(before, "op:"):
		if err := s.historyNeeded(runRecord, true); err != nil {
			return nil, "", err
		}
		seq, err := strconv.Atoi(strings.TrimPrefix(before, "op:"))
		if err != nil {
			return nil, "", api.ErrorMake(api.CodeRequestInvalid, "before %q names no op", before)
		}
		event, err := s.eventFind(runRecord.Identifier, strconv.Itoa(seq))
		if err != nil {
			return nil, "", err
		}
		if event.Kind != agenttrace.KindFile || event.Turn < 1 || event.Turn > len(runRecord.Turns) {
			return nil, "", api.ErrorMake(api.CodeRequestInvalid, "operation %d is not a file op of a turn", seq)
		}
		if s.historyLevel(runRecord.Sandbox) != api.HistoryOperations {
			if _, err := os.Stat(s.fileOpsPath(runRecord.Identifier)); err != nil {
				return nil, "", api.ErrorMake(api.CodeHistoryOff, "run %s kept snapshots only, revert to before a run or a turn", runRecord.Identifier)
			}
		}
		tree, err := s.treeAtOp(runRecord.Identifier, event.Turn, runRecord.Turns[event.Turn-1].StartSnapshot, seq)
		return tree, fmt.Sprintf("run %s op %d", runRecord.Identifier, seq), err
	case strings.HasPrefix(before, "snapshot:"):
		snapshotIdentifier := strings.TrimPrefix(before, "snapshot:")
		if len(snapshotIdentifier) != 64 || strings.Trim(snapshotIdentifier, "0123456789abcdef") != "" {
			return nil, "", api.ErrorMake(api.CodeRequestInvalid, "snapshot %q is not a tree hash", snapshotIdentifier)
		}
		tree, err := s.snapshotRead(snapshotIdentifier)
		if err != nil {
			return nil, "", api.ErrorMake(api.CodeHistoryOff, "no snapshot %s is kept", snapshotIdentifier)
		}
		return tree, "snapshot " + snapshotIdentifier, nil
	}
	return nil, "", api.ErrorMake(api.CodeRequestInvalid, "before %q is not run, turn:N, op:SEQ or snapshot:ID", before)
}

func (s *server) runRevert(w http.ResponseWriter, r *http.Request) error {
	var request api.RevertRequest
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
	if len(runRecord.Turns) == 0 {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s has no turn", runRecord.Identifier)
	}
	if s.historyLevel(runRecord.Sandbox) == api.HistoryOff {
		return api.ErrorMake(api.CodeHistoryOff, "sandbox %s keeps no file history", runRecord.Sandbox)
	}
	target, sandboxName, err := s.revertTarget(runRecord, request.Before)
	if err != nil {
		return err
	}
	var filters []func(string) bool
	for _, path := range request.Paths {
		filter, err := pathFilterParse(path)
		if err != nil {
			return err
		}
		filters = append(filters, filter)
	}
	selected := func(path string) bool {
		if len(filters) == 0 {
			return true
		}
		for _, filter := range filters {
			if filter(path) {
				return true
			}
		}
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if active := s.sandboxRuns[runRecord.Sandbox]; active != "" {
		return api.ErrorMake(api.CodeSandboxBusy, "sandbox %q has the active run %s", runRecord.Sandbox, active)
	}
	current, err := s.snapshotTake(runRecord.Sandbox)
	if err != nil {
		return err
	}
	currentTree, err := s.snapshotRead(current)
	if err != nil {
		return err
	}
	// The tree to write: the current one with the selected paths of target.
	wanted := map[string]treeEntry{}
	for _, e := range currentTree {
		wanted[e.path] = e
	}
	for _, change := range treeChanges(currentTree, target) {
		if !selected(change.path) {
			continue
		}
		if change.after == objectAbsent {
			delete(wanted, change.path)
			continue
		}
		for _, e := range target {
			if e.path == change.path {
				wanted[e.path] = e
			}
		}
	}
	var next []treeEntry
	for _, e := range wanted {
		next = append(next, e)
	}
	sort.Slice(next, func(i, j int) bool { return next[i].path < next[j].path })
	answer := api.RevertResult{Changes: []api.RevertChange{}, DryRun: request.DryRun}
	paths := map[string]bool{}
	for _, change := range treeChanges(currentTree, next) {
		action := "write"
		if change.after == objectAbsent {
			action = "delete"
		}
		answer.Changes = append(answer.Changes, api.RevertChange{Path: change.path, Action: action, Before: change.before, After: change.after})
		paths[change.path] = true
	}
	if conflicts := s.revertConflicts(runRecord, paths); len(conflicts) > 0 && !request.Force {
		return api.ErrorMake(api.CodeRevertConflict, "later runs changed the same paths: %s (give force to revert anyway)", strings.Join(conflicts, ", "))
	}
	answer.TreeHash = hashHex(treeText(next))
	foldersRemove := func() {
		if turn := s.revertTurn(runRecord, request.Before); turn > 0 {
			s.turnFoldersMadeRemove(runRecord, turn, selected)
		}
	}
	if request.DryRun || len(answer.Changes) == 0 {
		if !request.DryRun {
			foldersRemove()
		}
		answer.HistoryEntry = current
		return jsonWrite(w, http.StatusOK, answer)
	}
	if err := s.treeWrite(s.sandboxSpiffs(runRecord.Sandbox), next); err != nil {
		return err
	}
	foldersRemove()
	s.stampsMu.Lock()
	delete(s.stamps, runRecord.Sandbox)
	s.stampsMu.Unlock()
	after, err := s.snapshotTake(runRecord.Sandbox)
	if err != nil {
		return err
	}
	if err := s.historyAppend(runRecord.Sandbox, "revert before "+sandboxName, current, after); err != nil {
		return err
	}
	answer.HistoryEntry = current
	answer.TreeHash = after
	return jsonWrite(w, http.StatusOK, answer)
}

// revertConflicts names the later runs of the sandbox that changed any of
// the paths.
func (s *server) revertConflicts(runRecord api.Run, paths map[string]bool) []string {
	var conflicts []string
	for _, runIdentifier := range s.sandboxRunIDs(runRecord.Sandbox) {
		if runIdentifier <= runRecord.Identifier {
			continue
		}
		later, err := s.runRead(runIdentifier)
		if err != nil {
			continue
		}
		for _, t := range later.Turns {
			if t.StartSnapshot == "" || t.EndSnapshot == "" {
				continue
			}
			from, err1 := s.snapshotRead(t.StartSnapshot)
			to, err2 := s.snapshotRead(t.EndSnapshot)
			if err1 != nil || err2 != nil {
				continue
			}
			for _, change := range treeChanges(from, to) {
				if paths[change.path] {
					conflicts = append(conflicts, runIdentifier)
					break
				}
			}
			if len(conflicts) > 0 && conflicts[len(conflicts)-1] == runIdentifier {
				break
			}
		}
	}
	return conflicts
}

// sandboxFillFromRun writes the end of turn n of a run (its end when n is
// 0) into a new sandbox.
func (s *server) sandboxFillFromRun(sandboxName, runIdentifier string, n int) error {
	runRecord, err := s.runRead(runIdentifier)
	if os.IsNotExist(err) {
		return api.ErrorMake(api.CodeRunNotFound, "no run %q", runIdentifier)
	}
	if err != nil {
		return err
	}
	if err := s.historyNeeded(runRecord, false); err != nil {
		return err
	}
	if n == 0 {
		n = len(runRecord.Turns)
	}
	if n < 1 || n > len(runRecord.Turns) {
		return api.ErrorMake(api.CodeRequestInvalid, "run %s has %d turns", runIdentifier, len(runRecord.Turns))
	}
	snapshot := runRecord.Turns[n-1].EndSnapshot
	if snapshot == "" {
		snapshot = runRecord.Turns[n-1].StartSnapshot
	}
	tree, err := s.snapshotRead(snapshot)
	if err != nil {
		return err
	}
	return s.treeWrite(s.sandboxSpiffs(sandboxName), tree)
}

// historyBytesUsed is the size of the file versions the sandbox's history
// refers to: its runs' snapshots and file ops and its own history.
func (s *server) historyBytesUsed(sandboxName string) int64 {
	objects := map[string]bool{}
	for _, snapshot := range s.sandboxSnapshots(sandboxName) {
		if tree, err := s.snapshotRead(snapshot); err == nil {
			for _, e := range tree {
				objects[e.hash] = true
			}
		}
	}
	for _, runIdentifier := range s.sandboxRunIDs(sandboxName) {
		ops, _ := s.fileOpsRead(runIdentifier)
		for _, op := range ops {
			objects[op.before] = true
			objects[op.after] = true
		}
	}
	var total int64
	for hash := range objects {
		if len(hash) != 64 {
			continue
		}
		if objectFileStat, err := os.Stat(s.objectPath(hash)); err == nil {
			total += objectFileStat.Size()
		}
	}
	return total
}

// sandboxSnapshots are the snapshots the sandbox's runs and history name.
func (s *server) sandboxSnapshots(sandboxName string) []string {
	var snapshots []string
	for _, runIdentifier := range s.sandboxRunIDs(sandboxName) {
		if runRecord, err := s.runRead(runIdentifier); err == nil {
			for _, t := range runRecord.Turns {
				snapshots = append(snapshots, t.StartSnapshot, t.EndSnapshot)
			}
		}
	}
	if content, err := os.ReadFile(filepath.Join(s.sandboxDir(sandboxName), "history.txt")); err == nil {
		for _, line := range strings.Split(string(content), "\n") {
			fields := strings.Split(line, "\t")
			if len(fields) == 4 {
				snapshots = append(snapshots, fields[2], fields[3])
			}
		}
	}
	var kept []string
	for _, snapshot := range snapshots {
		if snapshot != "" {
			kept = append(kept, snapshot)
		}
	}
	return kept
}

// historyPrune keeps a sandbox's history under its cap: the oldest runs
// first lose their op level versions, then their snapshots. Their tapes
// and logs stay.
func (s *server) historyPrune(sandboxName string) {
	found, err := s.sandboxSettingsRead(sandboxName)
	if err != nil {
		return
	}
	limit := found.getInt("history_bytes")
	if limit <= 0 || s.historyBytesUsed(sandboxName) <= limit {
		return
	}
	runIdentifiers := s.sandboxRunIDs(sandboxName)
	for _, level := range []string{"operations", "snapshots"} {
		for _, runIdentifier := range runIdentifiers {
			if s.historyBytesUsed(sandboxName) <= limit {
				s.objectsCollect()
				return
			}
			s.mu.Lock()
			r, err := s.runFindLocked(runIdentifier)
			if err != nil || r.turn != nil || (level == "operations" && r.record.HistoryPruned != "") || r.record.HistoryPruned == "snapshots" {
				s.mu.Unlock()
				continue
			}
			os.Remove(s.fileOpsPath(runIdentifier))
			r.record.HistoryPruned = level
			if level == "snapshots" {
				for i := range r.record.Turns {
					r.record.Turns[i].StartSnapshot = ""
					r.record.Turns[i].EndSnapshot = ""
					s.turnSave(runIdentifier, r.record.Turns[i])
				}
				os.Remove(filepath.Join(s.sandboxDir(sandboxName), "history.txt"))
			}
			s.runSave(r)
			s.mu.Unlock()
		}
	}
	s.objectsCollect()
}

// objectsCollect removes the snapshots and objects nothing names any more.
// Files written in the last ten minutes or since the oldest active turn
// began stay, since a turn's new versions are named only when it ends.
func (s *server) objectsCollect() {
	cutoff := time.Now().Add(-10 * time.Minute)
	s.mu.Lock()
	for _, r := range s.runs {
		if r.turn != nil && len(r.record.Turns) > 0 && r.record.Turns[len(r.record.Turns)-1].Start.Before(cutoff) {
			cutoff = r.record.Turns[len(r.record.Turns)-1].Start
		}
	}
	s.mu.Unlock()
	snapshots := map[string]bool{}
	objects := map[string]bool{}
	names, _ := s.sandboxNames()
	for _, sandboxName := range names {
		for _, snapshot := range s.sandboxSnapshots(sandboxName) {
			snapshots[snapshot] = true
		}
	}
	entries, _ := os.ReadDir(filepath.Join(s.stateFolder, "runs"))
	for _, e := range entries {
		runRecord, err := s.runRead(e.Name())
		if err != nil {
			continue
		}
		for _, t := range runRecord.Turns {
			snapshots[t.StartSnapshot] = true
			snapshots[t.EndSnapshot] = true
		}
		ops, _ := s.fileOpsRead(e.Name())
		for _, op := range ops {
			objects[op.before] = true
			objects[op.after] = true
		}
	}
	snapshotFiles, _ := os.ReadDir(filepath.Join(s.stateFolder, "snapshots"))
	for _, file := range snapshotFiles {
		snapshotIdentifier := strings.TrimSuffix(file.Name(), ".txt")
		if snapshotFileStat, err := file.Info(); err == nil && !snapshots[snapshotIdentifier] && snapshotFileStat.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(s.stateFolder, "snapshots", file.Name()))
			continue
		}
		if tree, err := s.snapshotRead(snapshotIdentifier); err == nil {
			for _, e := range tree {
				objects[e.hash] = true
			}
		}
	}
	filepath.WalkDir(filepath.Join(s.stateFolder, "objects"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		hash := filepath.Base(filepath.Dir(path)) + d.Name()
		if objectFileStat, err := d.Info(); err == nil && !objects[hash] && objectFileStat.ModTime().Before(cutoff) {
			os.Remove(path)
		}
		return nil
	})
}
