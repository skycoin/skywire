// Package agenttrace is the trace of one run of a micro agent: its model
// calls, the tool calls inside them, its file commands and its osproc runs,
// each captured where the run meets its host. A trace is NDJSON, one Event
// per line. It is a host side file and never passes through a CX program,
// which keeps JSON on the model path only (skycoin-cx docs/Requirements.md
// requirement 12).
//
// The events come from three places. ExchangeWriter turns each model
// request and reply that a host sends for the agent, backendstore serve or
// a page, into an llm event and its tool events. TextEventsRead turns the
// text trace of the cx host commands, which cx --trace writes and
// skycoin-cx t1-cx-core-hosttrace makes, into file and proc events.
// TapeEventsRead turns the tape of a recorded run into the same events, so
// a recording can be shown and a new run compared with it.
package agenttrace

import (
	"bufio"
	"encoding/json"
	"io"
	"sort"
	"sync"
)

// The kinds of an Event.
const (
	KindRun  = "run"
	KindLLM  = "llm"
	KindTool = "tool"
	KindFile = "file"
	KindProc = "proc"
	// KindState is a change of a run's state that a host made, such as a
	// pause, a resume or the start and end of a turn.
	KindState = "state"
)

// The sources of an Event: who captured it.
const (
	SourceModel = "model"
	SourceCx    = "cx"
	SourceTape  = "tape"
	// SourceServer is the agent server, for the tool runs and state changes
	// it makes.
	SourceServer = "server"
)

// The file operations of a file Event.
const (
	FileOperationRead      = "read"
	FileOperationWrite     = "write"
	FileOperationAppend    = "append"
	FileOperationOpen      = "open"
	FileOperationClose     = "close"
	FileOperationDelete    = "delete"
	FileOperationList      = "list"
	FileOperationMkdir     = "mkdir"
	FileOperationRmdir     = "rmdir"
	FileOperationSeek      = "seek"
	FileOperationSync      = "sync"
	FileOperationDirectory = "cwd"
)

// Event is one line of a trace. Kind says which of the groups of fields
// below are set. Times are Unix nanoseconds, zero when the source has no
// clock, as a tape has none.
type Event struct {
	Sequence     int    `json:"seq"`
	Kind         string `json:"kind"`
	Source       string `json:"source,omitempty"`
	StartNano    int64  `json:"start_ns,omitempty"`
	DurationNano int64  `json:"duration_ns,omitempty"`
	// Turn is the turn of a run of several turns, one cx process each.
	Turn int `json:"turn,omitempty"`

	// run: the agent, its mode, the task it was given and its output.
	Agent  string `json:"agent,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Task   string `json:"task,omitempty"`
	Output string `json:"output,omitempty"`

	// llm: one model request and its reply, as the agent sent and read them.
	URL       string `json:"url,omitempty"`
	Model     string `json:"model,omitempty"`
	Status    int    `json:"status,omitempty"`
	TokensIn  int    `json:"tokens_in,omitempty"`
	TokensOut int    `json:"tokens_out,omitempty"`
	Request   string `json:"request,omitempty"`
	Reply     string `json:"reply,omitempty"`
	// Images are the images of the request, by hash and size; the
	// request names them, and holds no image bytes.
	Images []Image `json:"images,omitempty"`
	// Cache is hit, miss or off when a host answered from a reply cache, and
	// the costs are in US dollars: spent, or saved by a cache hit.
	Cache            string  `json:"cache,omitempty"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
	CostSavedUSD     float64 `json:"cost_saved_usd,omitempty"`
	TokensCacheRead  int     `json:"tokens_cache_read,omitempty"`
	TokensCacheWrite int     `json:"tokens_cache_write,omitempty"`
	// The reported flags tell a count of 0 from one the reply did not hold.
	TokensCacheReadReported  bool `json:"tokens_cache_read_reported,omitempty"`
	TokensCacheWriteReported bool `json:"tokens_cache_write_reported,omitempty"`

	// tool: a tool_use block of a reply and the tool_result block of the
	// next request that answers it. The time runs from the reply to that
	// request.
	ToolName           string          `json:"tool,omitempty"`
	ToolCallIdentifier string          `json:"tool_id,omitempty"`
	ToolInput          json.RawMessage `json:"input,omitempty"`
	ToolResult         string          `json:"result,omitempty"`
	ToolFailed         bool            `json:"failed,omitempty"`

	// file: an operation on a path. Delta is the line diff of a write or
	// append against the content before, BeforeFound whether there was one.
	Operation   string `json:"op,omitempty"`
	Path        string `json:"path,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
	Code        int    `json:"code,omitempty"`
	BeforeFound bool   `json:"before_found,omitempty"`
	Delta       string `json:"delta,omitempty"`
	// BeforeHash and AfterHash are the SHA-256 of the content before and
	// after a write when a host keeps the versions. ContentBefore and
	// ContentAfter are the content itself as read from the text trace of
	// cx; they are never written to a trace.
	BeforeHash    string `json:"before_hash,omitempty"`
	AfterHash     string `json:"after_hash,omitempty"`
	ContentBefore string `json:"-"`
	ContentAfter  string `json:"-"`

	// proc: an osproc run, its command line, folder, codes and output.
	Command   string `json:"command,omitempty"`
	Directory string `json:"dir,omitempty"`
	RunError  int    `json:"run_error,omitempty"`
	ExitCode  int    `json:"exit_code,omitempty"`
	Stderr    string `json:"stderr,omitempty"`

	// state: the new state of the run, with a word on why in Output.
	State string `json:"state,omitempty"`
}

//go:generate go run ../jsoncodec-gen-main-go -out json-codec-methods-generated.go

// EventsWrite writes events as NDJSON, one line each.
func EventsWrite(w io.Writer, events []Event) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	for i := range events {
		if err := encoder.Encode(&events[i]); err != nil {
			return err
		}
	}
	return nil
}

// EventsRead reads an NDJSON trace. A line that is the text trace of cx
// instead is read with TextEventsRead, so a viewer takes either file.
func EventsRead(r io.Reader) ([]Event, error) {
	reader := bufio.NewReader(r)
	first, err := reader.Peek(1)
	if err == io.EOF {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if first[0] == '#' {
		return TextEventsRead(reader)
	}
	var events []Event
	decoder := json.NewDecoder(reader)
	for {
		var event Event
		if err := decoder.Decode(&event); err == io.EOF {
			return events, nil
		} else if err != nil {
			return events, err
		}
		events = append(events, event)
	}
}

// EventsMerge joins the events of several traces of one run by start time,
// keeping the order of each trace among events of equal time, and numbers
// them again from 1.
func EventsMerge(traces ...[]Event) []Event {
	var merged []Event
	for _, events := range traces {
		merged = append(merged, events...)
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].StartNano < merged[j].StartNano })
	for i := range merged {
		merged[i].Sequence = i + 1
	}
	return merged
}

// EventsCount counts the events of each kind.
func EventsCount(events []Event) map[string]int {
	counts := map[string]int{}
	for _, event := range events {
		counts[event.Kind]++
	}
	return counts
}

// StreamWriter writes the events of a run as they happen, numbered from 1,
// one NDJSON line each. It is safe for concurrent use.
type StreamWriter struct {
	mutex    sync.Mutex
	encoder  *json.Encoder
	sequence int
}

// StreamWriterMake returns a writer of events to w.
func StreamWriterMake(w io.Writer) *StreamWriter {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return &StreamWriter{encoder: encoder}
}

// StreamSequenceSet makes the next event number n+1, to go on appending to
// a trace of n events.
func (writer *StreamWriter) StreamSequenceSet(n int) {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	writer.sequence = n
}

// StreamEventsWrite numbers events and writes them.
func (writer *StreamWriter) StreamEventsWrite(events ...Event) error {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	for i := range events {
		writer.sequence++
		events[i].Sequence = writer.sequence
		if err := writer.encoder.Encode(&events[i]); err != nil {
			return err
		}
	}
	return nil
}
