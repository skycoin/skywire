package agentserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	agenttrace "github.com/skycoin/skycoin-cx-agents/agenttrace-go"
)

// The log of a run is its trace, agenttrace events in
// DATA/runs/RUN/events.ndjson (design 2.10). The server writes the llm and
// tool events of each model exchange, the proc event of each tool it runs
// and the state events; the file events come from the cx --trace text of
// each turn. Events are numbered in the order they are written.

// runLog is the open log of a run.
type runLog struct {
	mu     sync.Mutex
	file   *os.File
	writer *agenttrace.StreamWriter
	tracer *agenttrace.ExchangeTracer
	// count is the number of events written.
	count int
}

func (s *server) runLogOpen(r *run) (*runLog, error) {
	s.logsMu.Lock()
	defer s.logsMu.Unlock()
	if l := s.logs[r.record.Identifier]; l != nil {
		return l, nil
	}
	path := filepath.Join(s.runDir(r.record.Identifier), "events.ndjson")
	count := 0
	if existing, err := os.ReadFile(path); err == nil {
		count = bytes.Count(existing, []byte("\n"))
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	writer := agenttrace.StreamWriterMake(file)
	writer.StreamSequenceSet(count)
	l := &runLog{file: file, writer: writer, tracer: agenttrace.ExchangeTracerMake(agenttrace.SourceModel), count: count}
	s.logs[r.record.Identifier] = l
	return l, nil
}

// runLogClose closes the log of a run whose turn ended.
func (s *server) runLogClose(runIdentifier string) {
	s.logsMu.Lock()
	defer s.logsMu.Unlock()
	if l := s.logs[runIdentifier]; l != nil {
		l.file.Close()
		delete(s.logs, runIdentifier)
	}
}

// eventsWrite numbers and appends events to the run's log and wakes the
// followers.
func (s *server) eventsWrite(r *run, events ...agenttrace.Event) {
	if len(events) == 0 {
		return
	}
	l, err := s.runLogOpen(r)
	if err != nil {
		return
	}
	s.mu.Lock()
	turn := len(r.record.Turns)
	if r.turn != nil {
		turn = r.turn.turnIndex
	}
	s.mu.Unlock()
	for i := range events {
		if events[i].Turn == 0 {
			events[i].Turn = turn
		}
	}
	l.mu.Lock()
	l.writer.StreamEventsWrite(events...)
	l.count += len(events)
	l.mu.Unlock()
	s.mu.Lock()
	r.changeSignal()
	s.mu.Unlock()
}

// llmEvent writes the tool events the request answers and the llm event
// of an exchange, with its cache state and cost.
func (s *server) llmEvent(r *run, e exchange) {
	l, err := s.runLogOpen(r)
	if err != nil {
		return
	}
	events := l.tracer.ExchangeEvents(agenttrace.Exchange{
		URL:       api.BackendURLName + "/v1/messages",
		Request:   e.request,
		Status:    e.status,
		Reply:     e.reply,
		StartNano: e.start.UnixNano(),
		EndNano:   e.start.Add(time.Duration(e.elapsedNanoseconds)).UnixNano(),
	})
	for i := range events {
		if events[i].Kind != agenttrace.KindLLM {
			continue
		}
		events[i].Cache = e.cache
		if e.cache == cacheHit {
			events[i].CostSavedUSD = e.costUSD
		} else {
			events[i].CostUSD = e.costUSD
		}
		events[i].TokensCacheRead = int(e.usage.TokensCacheRead)
		events[i].TokensCacheWrite = int(e.usage.TokensCacheWrite)
		events[i].TokensCacheReadReported = e.usage.CacheReadReported
		events[i].TokensCacheWriteReported = e.usage.CacheWriteReported
		if e.model != "" {
			events[i].Model = e.model
		}
	}
	s.eventsWrite(r, events...)
}

// toolEvent writes the proc event of a code tool the server ran.
func (s *server) toolEvent(r *run, toolRunResult toolResult) {
	event := agenttrace.Event{
		Kind:         agenttrace.KindProc,
		Source:       agenttrace.SourceServer,
		StartNano:    toolRunResult.start.UnixNano(),
		DurationNano: toolRunResult.elapsedNanoseconds,
		ToolName:     toolRunResult.toolName,
		Command:      strings.Join(toolRunResult.command, " "),
		ExitCode:     toolRunResult.exitCode,
		Output:       toolRunResult.stdout,
		Stderr:       toolRunResult.stderr,
	}
	if toolRunResult.runError != "" {
		event.RunError = 1
		event.Stderr += toolRunResult.runError
	}
	s.eventsWrite(r, event)
}

// stateEvent writes a state event: paused, resumed, turn start or end.
func (s *server) stateEvent(r *run, state, detail string) {
	s.eventsWrite(r, agenttrace.Event{Kind: agenttrace.KindState, Source: agenttrace.SourceServer, StartNano: time.Now().UnixNano(), State: state, Output: detail})
}

// traceFollower turns the cx --trace text of a turn into file events
// while the turn runs. The text folds the commands of an open file into
// one event at its close, so the whole text is read again on each poll
// and only events past those already written are kept.
type traceFollower struct {
	path    string
	written int
}

// traceEventsKept keeps the file events of the agent's files: paths below
// spiffs/. The run's own files (tape, clock, token, request scratch) and
// the osproc runs of the run client, which are the llm and tool events
// again, are left out.
func traceEventsKept(events []agenttrace.Event) []agenttrace.Event {
	var kept []agenttrace.Event
	for _, e := range events {
		if e.Kind != agenttrace.KindFile {
			continue
		}
		if !strings.HasPrefix(e.Path, "spiffs/") && e.Path != "spiffs" {
			continue
		}
		e.Source = agenttrace.SourceCx
		kept = append(kept, e)
	}
	return kept
}

// traceRead reads the trace so far. While the turn runs a file still open
// at the end gives no event yet.
func (f *traceFollower) traceRead(final bool) []agenttrace.Event {
	content, err := os.ReadFile(f.path)
	if err != nil || len(content) == 0 {
		return nil
	}
	if !final {
		if cut := bytes.LastIndexByte(content, '\n'); cut >= 0 {
			content = content[:cut+1]
		}
	}
	events, _ := agenttrace.TextEventsRead(bytes.NewReader(content))
	if !final {
		for len(events) > 0 && events[len(events)-1].Operation == agenttrace.FileOperationOpen && events[len(events)-1].Code == 0 {
			events = events[:len(events)-1]
		}
	}
	kept := traceEventsKept(events)
	if len(kept) <= f.written {
		return nil
	}
	fresh := kept[f.written:]
	f.written = len(kept)
	return fresh
}

// fileEventsWrite stores the before and after content of each write as
// objects (history level operations) and writes the events.
func (s *server) fileEventsWrite(r *run, events []agenttrace.Event, keep bool) {
	for i := range events {
		e := &events[i]
		if keep && e.Operation == agenttrace.FileOperationWrite {
			if e.BeforeFound {
				e.BeforeHash, _ = s.objectWrite([]byte(e.ContentBefore))
			}
			e.AfterHash, _ = s.objectWrite([]byte(e.ContentAfter))
		}
	}
	s.eventsWrite(r, events...)
	if keep {
		s.fileOpsRecord(r, events)
	}
}

// eventsRead reads the log of a run, filtered.
func (s *server) eventsRead(runIdentifier string, filter eventsFilter) ([]agenttrace.Event, error) {
	file, err := os.Open(filepath.Join(s.runDir(runIdentifier), "events.ndjson"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var events []agenttrace.Event
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<16), 1<<30)
	for scanner.Scan() {
		var e agenttrace.Event
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			continue
		}
		if filter.match(e) {
			events = append(events, e)
		}
	}
	return events, scanner.Err()
}

type eventsFilter struct {
	after int
	kinds map[string]bool
	turn  int
}

func (f eventsFilter) match(e agenttrace.Event) bool {
	return e.Sequence > f.after && (len(f.kinds) == 0 || f.kinds[e.Kind]) && (f.turn == 0 || e.Turn == f.turn)
}

func eventsFilterParse(r *http.Request) (eventsFilter, int, error) {
	query := r.URL.Query()
	var filter eventsFilter
	var err error
	if text := query.Get("after"); text != "" {
		if filter.after, err = strconv.Atoi(text); err != nil {
			return filter, 0, api.ErrorMake(api.CodeRequestInvalid, "after %q is not a number", text)
		}
	}
	if text := query.Get("turn"); text != "" {
		if filter.turn, err = strconv.Atoi(text); err != nil {
			return filter, 0, api.ErrorMake(api.CodeRequestInvalid, "turn %q is not a number", text)
		}
	}
	if text := query.Get("kind"); text != "" {
		filter.kinds = map[string]bool{}
		for _, kind := range strings.Split(text, ",") {
			filter.kinds[kind] = true
		}
	}
	limit := 0
	if text := query.Get("limit"); text != "" {
		if limit, err = strconv.Atoi(text); err != nil {
			return filter, 0, api.ErrorMake(api.CodeRequestInvalid, "limit %q is not a number", text)
		}
	}
	return filter, limit, nil
}

// runEvents answers the log of a run as NDJSON. With follow=1 it stays
// open and sends new events as they come, until the run has no turn in
// its process and every event is sent.
func (s *server) runEvents(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	filter, limit, err := eventsFilterParse(r)
	if err != nil {
		return err
	}
	follow := r.URL.Query().Get("follow") == "1"
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	flusher, _ := w.(http.Flusher)
	sent := 0
	for {
		s.mu.Lock()
		changed := found.changed
		active := api.RunActive(found.record.State)
		s.mu.Unlock()
		events, err := s.eventsRead(found.record.Identifier, filter)
		if err != nil {
			return err
		}
		for _, e := range events {
			if err := encoder.Encode(&e); err != nil {
				return nil
			}
			filter.after = e.Sequence
			sent++
			if limit > 0 && sent >= limit {
				return nil
			}
		}
		if flusher != nil {
			flusher.Flush()
		}
		if !follow || (!active && len(events) == 0) {
			return nil
		}
		select {
		case <-changed:
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
			return nil
		}
	}
}

// operation rows of the operations list.
func operationOf(e agenttrace.Event, history string) api.Operation {
	op := api.Operation{
		Sequence:    e.Sequence,
		Turn:        e.Turn,
		Kind:        e.Kind,
		Start:       time.Unix(0, e.StartNano),
		DurationNS:  e.DurationNano,
		Model:       e.Model,
		Status:      e.Status,
		TokensIn:    e.TokensIn,
		TokensOut:   e.TokensOut,
		CostUSD:     e.CostUSD,
		Cache:       e.Cache,
		ToolName:    e.ToolName,
		Failed:      e.ToolFailed,
		FileOp:      e.Operation,
		Path:        e.Path,
		Bytes:       e.Bytes,
		Code:        e.Code,
		Command:     e.Command,
		ExitCode:    e.ExitCode,
		State:       e.State,
		BeforeHash:  e.BeforeHash,
		AfterHash:   e.AfterHash,
		DiffPresent: e.Delta != "" || e.AfterHash != "",
	}
	op.Revertible = e.Kind == agenttrace.KindFile && history == api.HistoryOperations && (e.AfterHash != "" || e.Operation == agenttrace.FileOperationDelete)
	return op
}

func (s *server) runOperations(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	filter, _, err := eventsFilterParse(r)
	if err != nil {
		return err
	}
	events, err := s.eventsRead(found.record.Identifier, filter)
	if err != nil {
		return err
	}
	history := s.historyLevel(found.record.Sandbox)
	rows := []api.Operation{}
	for _, e := range events {
		if e.Kind == agenttrace.KindState {
			continue
		}
		rows = append(rows, operationOf(e, history))
	}
	// The log is in the order the events were written; the file events of
	// the cx trace come up to 200 ms late, so the rows go by start time.
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Start.Before(rows[j].Start) })
	return jsonWrite(w, http.StatusOK, rows)
}

// eventFind is the event of a run with sequence number seq.
func (s *server) eventFind(runIdentifier, text string) (agenttrace.Event, error) {
	seq, err := strconv.Atoi(text)
	if err != nil {
		return agenttrace.Event{}, api.ErrorMake(api.CodeRequestInvalid, "operation %q is not a number", text)
	}
	events, err := s.eventsRead(runIdentifier, eventsFilter{after: seq - 1})
	if err != nil {
		return agenttrace.Event{}, err
	}
	if len(events) == 0 || events[0].Sequence != seq {
		return agenttrace.Event{}, api.ErrorMake(api.CodeOperationNotFound, "run %s has no operation %d", runIdentifier, seq)
	}
	return events[0], nil
}

func (s *server) runOperationShow(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	event, err := s.eventFind(found.record.Identifier, r.PathValue("seq"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(event)
}
