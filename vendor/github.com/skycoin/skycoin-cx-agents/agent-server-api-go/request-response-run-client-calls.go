package agentserverapi

import (
	"encoding/json"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/skycoin/skycoin-cx-agents/jsoncodec-go"
)

// Run states. A run is one conversation of one agent in one sandbox, a
// turn one message and the agent's work on it, one cx process.
const (
	RunStateStarting     = "starting"
	RunStateRunning      = "running"
	RunStateIdle         = "idle"
	RunStatePausing      = "pausing"
	RunStatePaused       = "paused"
	RunStateCheckpointed = "checkpointed"
	RunStateStopping     = "stopping"
	RunStateStopped      = "stopped"
	RunStateFinished     = "finished"
	RunStateFailed       = "failed"
	RunStateImported     = "imported"
)

// Run modes, cache modes and the reasons of a state.
const (
	ModeRecord        = "record"
	ModeLive          = "live"
	ModeReplay        = "replay"
	CacheUse          = "use"
	CacheRefresh      = "refresh"
	CacheOff          = "off"
	ReasonUser        = "user"
	ReasonCostLimit   = "cost_limit"
	ReasonHoldLimit   = "hold_limit"
	ReasonServerStop  = "server_stop"
	ReasonTurnFailed  = "turn_failed"
	ReasonWallLimit   = "wall_limit"
	BoundaryModel     = "model"
	BoundaryTool      = "tool"
	BoundaryTurn      = "turn"
	ExecutorAuto      = "auto"
	ExecutorOld       = "old"
	ExecutorVM        = "vm"
	ExecutorWasm      = "wasm"
	BackendStub       = "stub"
	MaxCostUSDDefault = 1.0
	WallSecondsMost   = 600
)

// RunActive says whether a run in this state has, or may soon have, a
// process.
func RunActive(state string) bool {
	switch state {
	case RunStateStarting, RunStateRunning, RunStatePausing, RunStatePaused, RunStateStopping:
		return true
	}
	return false
}

// AgentNameDefault is the agent of a run start that names none, and the
// one the GUI and the CLI pick.
const AgentNameDefault = "cx-agent"

// SandboxNameDefault is the sandbox the server makes on a start that finds
// no sandbox, so the GUI can chat at once.
const SandboxNameDefault = "default"

// RunStart is the request of POST /v1/runs. An empty Agent is
// AgentNameDefault.
type RunStart struct {
	Sandbox         string `json:"sandbox"`
	Agent           string `json:"agent"`
	UserRequestText string `json:"message"`
	// Images are /spiffs/ paths of images in the sandbox the message
	// attaches. The server reads them; the agent sends only the paths.
	Images         []string `json:"images,omitempty"`
	Mode           string   `json:"mode,omitempty"`
	Backend        string   `json:"backend,omitempty"`
	Model          string   `json:"model,omitempty"`
	CodeTools      []string `json:"code_tools,omitempty"`
	Executor       string   `json:"executor,omitempty"`
	Cache          string   `json:"cache,omitempty"`
	MaxCostUSD     *float64 `json:"max_cost_usd,omitempty"`
	MaxReplyTokens int      `json:"max_reply_tokens,omitempty"`
	Reasoning      string   `json:"reasoning,omitempty"`
	WallSeconds    int      `json:"wall_seconds,omitempty"`
	// Clock fixes the values the agent's clock reads, one per read and the
	// last one again when used up, for a repeatable run.
	Clock []int64 `json:"clock,omitempty"`
}

// Totals are the summed counts of a run or a turn.
type Totals struct {
	TokensIn   int64 `json:"tokens_in"`
	TokensOut  int64 `json:"tokens_out"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	// The reported flags are false when no reply held the count, which is not
	// the same as a count of 0.
	CacheReadReported  bool    `json:"cache_read_reported,omitempty"`
	CacheWriteReported bool    `json:"cache_write_reported,omitempty"`
	CostUSD            float64 `json:"cost_usd"`
	CostSavedUSD       float64 `json:"cost_saved_usd"`
	CostUnknown        bool    `json:"cost_unknown,omitempty"`
	CacheHits          int     `json:"cache_hits"`
	CacheMisses        int     `json:"cache_misses"`
	Rounds             int     `json:"rounds"`
	// ToolRuns counts the tool calls of the model replies, of every tool.
	ToolRuns     int     `json:"tool_runs"`
	ModelSeconds float64 `json:"model_seconds"`
	WallSeconds  float64 `json:"wall_seconds"`
}

// TokenCountsText names the token counts on one line. Input is what the
// prefix cache of the LLM service neither read nor wrote.
func (t Totals) TokenCountsText() string {
	cached := func(count int64, reported bool) string {
		if !reported {
			return "not reported"
		}
		return strconv.FormatInt(count, 10)
	}
	return "tokens: input " + strconv.FormatInt(t.TokensIn, 10) + ", cached read " + cached(t.CacheRead, t.CacheReadReported) +
		", cached written " + cached(t.CacheWrite, t.CacheWriteReported) + ", output " + strconv.FormatInt(t.TokensOut, 10)
}

// Turn is one message and the agent's work on it.
type Turn struct {
	TurnIndex       int       `json:"n"`
	UserRequestText string    `json:"message"`
	Images          []string  `json:"images,omitempty"`
	Start           time.Time `json:"start"`
	End             time.Time `json:"end,omitzero"`
	ExitCode        int       `json:"exit_code"`
	Answer          string    `json:"answer"`
	Interrupted     bool      `json:"interrupted,omitempty"`
	StartSnapshot   string    `json:"start_snapshot,omitempty"`
	EndSnapshot     string    `json:"end_snapshot,omitempty"`
	TapeHash        string    `json:"tape_hash,omitempty"`
	RecordHead      string    `json:"record_head,omitempty"`
	Totals          Totals    `json:"totals"`
}

// Run is the answer of run show and run start.
type Run struct {
	Identifier     string    `json:"id"`
	Sandbox        string    `json:"sandbox"`
	Agent          string    `json:"agent"`
	AgentTreeHash  string    `json:"agent_tree_hash"`
	CXVersion      string    `json:"cx_version"`
	Executor       string    `json:"executor"`
	Mode           string    `json:"mode"`
	Backend        string    `json:"backend"`
	Model          string    `json:"model"`
	CodeTools      []string  `json:"code_tools"`
	Cache          string    `json:"cache"`
	MaxCostUSD     float64   `json:"max_cost_usd"`
	MaxReplyTokens int       `json:"max_reply_tokens,omitempty"`
	Reasoning      string    `json:"reasoning,omitempty"`
	WallSeconds    int       `json:"wall_seconds"`
	Clock          []int64   `json:"clock,omitempty"`
	PolicyHash     string    `json:"policy_hash,omitempty"`
	State          string    `json:"state"`
	Reason         string    `json:"reason,omitempty"`
	Boundary       string    `json:"boundary,omitempty"`
	Turns          []Turn    `json:"turns"`
	Totals         Totals    `json:"totals"`
	Created        time.Time `json:"created"`
	Started        time.Time `json:"started,omitzero"`
	Ended          time.Time `json:"ended,omitzero"`
	ReplayOf       string    `json:"replay_of,omitempty"`
	Replay         *Replay   `json:"replay,omitempty"`
	Checks         []string  `json:"checks"`
	// HistoryPruned is operations or snapshots when the cap of the sandbox
	// history removed that much of the run's file versions.
	HistoryPruned string `json:"history_pruned,omitempty"`
}

// RunSummary is one row of run list.
type RunSummary struct {
	Identifier string    `json:"id"`
	Sandbox    string    `json:"sandbox"`
	Agent      string    `json:"agent"`
	Mode       string    `json:"mode"`
	State      string    `json:"state"`
	Turns      int       `json:"turns"`
	TokensIn   int64     `json:"tokens_in"`
	TokensOut  int64     `json:"tokens_out"`
	CostUSD    float64   `json:"cost_usd"`
	Created    time.Time `json:"created"`
	Updated    time.Time `json:"updated"`
}

// RunListFilter narrows run list.
type RunListFilter struct {
	Sandbox string
	Agent   string
	State   string
	Limit   int
	After   string
}

// RunSend is the request of POST /v1/runs/RUN/messages.
type RunSend struct {
	UserRequestText string   `json:"message"`
	Images          []string `json:"images,omitempty"`
}

// RunSent is the answer of a message sent to a run.
type RunSent struct {
	Turn int `json:"turn"`
	Run  Run `json:"run"`
}

// RunResume is the request of resume, to raise a cost limit.
type RunResume struct {
	MaxCostUSD *float64 `json:"max_cost_usd,omitempty"`
}

// RunStop is the request of stop.
type RunStop struct {
	Force bool `json:"force,omitempty"`
}

// Replay is the result of a replay run, per turn.
type Replay struct {
	Same  bool          `json:"same"`
	Turns []ReplayTurn  `json:"turns"`
	First *ReplayDiffer `json:"first_difference,omitempty"`
}

// ReplayTurn compares one replayed turn with the original.
type ReplayTurn struct {
	TurnIndex   int    `json:"n"`
	Same        bool   `json:"same"`
	ExitCode    int    `json:"exit_code"`
	FailureText string `json:"message,omitempty"`
}

// ReplayDiffer names the first value that differs.
type ReplayDiffer struct {
	Code        string `json:"code"`
	Turn        int    `json:"turn"`
	ValueName   string `json:"value"`
	Executor    string `json:"executor,omitempty"`
	Repeat      int    `json:"repeat,omitempty"`
	Want        string `json:"want"`
	Got         string `json:"got"`
	FailureText string `json:"message,omitempty"`
}

// CodeReplayDiverged marks a replay or check result that differs. It is
// a result field, never an HTTP error.
const CodeReplayDiverged = "replay_diverged"

var (
	RouteRunStart  = Route{"POST", "/v1/runs"}
	RouteRunList   = Route{"GET", "/v1/runs"}
	RouteRunShow   = Route{"GET", "/v1/runs/{run}"}
	RouteRunDelete = Route{"DELETE", "/v1/runs/{run}"}
	RouteRunSend   = Route{"POST", "/v1/runs/{run}/messages"}
	RouteRunPause  = Route{"POST", "/v1/runs/{run}/pause"}
	RouteRunResume = Route{"POST", "/v1/runs/{run}/resume"}
	RouteRunStop   = Route{"POST", "/v1/runs/{run}/stop"}

	// The run client routes. Only the run client of a run calls them, with
	// the run token; they are not CLI or GUI operations.
	RouteRunClientPost = Route{"POST", "/v1/runs/{run}/client/post"}
	RouteRunClientTool = Route{"POST", "/v1/runs/{run}/client/tool"}
	RouteRunClientHead = Route{"POST", "/v1/runs/{run}/client/head"}
)

// RunClientRoutes are the routes a run token may call.
var RunClientRoutes = []Route{RouteRunClientPost, RouteRunClientTool, RouteRunClientHead}

func (c *Client) RunStart(in RunStart) (Run, error) {
	var out Run
	if err := c.call(RouteRunStart, nil, nil, in, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunList(filter RunListFilter) ([]RunSummary, error) {
	query := url.Values{}
	for key, filterValue := range map[string]string{"sandbox": filter.Sandbox, "agent": filter.Agent, "state": filter.State, "after": filter.After} {
		if filterValue != "" {
			query.Set(key, filterValue)
		}
	}
	if filter.Limit > 0 {
		query.Set("limit", strconv.Itoa(filter.Limit))
	}
	var out []RunSummary
	if err := c.call(RouteRunList, nil, query, nil, listRead(&out)); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunShow(run string) (Run, error) {
	var out Run
	if err := c.call(RouteRunShow, []string{run}, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunDelete(run string) (Deleted, error) {
	var out Deleted
	if err := c.call(RouteRunDelete, []string{run}, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunSend(run, userRequestText string, images ...string) (RunSent, error) {
	var out RunSent
	if err := c.call(RouteRunSend, []string{run}, nil, RunSend{UserRequestText: userRequestText, Images: images}, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunPause(run string) (Run, error) {
	var out Run
	if err := c.call(RouteRunPause, []string{run}, nil, emptyObject{}, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunResume(run string, in RunResume) (Run, error) {
	var out Run
	if err := c.call(RouteRunResume, []string{run}, nil, in, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunStop(run string, force bool) (Run, error) {
	var out Run
	if err := c.call(RouteRunStop, []string{run}, nil, RunStop{Force: force}, &out); err != nil {
		return out, err
	}
	return out, nil
}

// RunClientCall is a run client request: the body in, the bytes out.
func (c *Client) RunClientCall(route Route, run string, query url.Values, body io.Reader) ([]byte, error) {
	response, err := c.Send(Request{Route: route, Values: []string{run}, Query: query, Body: body, ContentType: "application/octet-stream"})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return io.ReadAll(response.Body)
}

// Cache is the answer of cache show, for the shared model cache.
type Cache struct {
	Path      string    `json:"path"`
	Entries   int       `json:"entries"`
	Bytes     int64     `json:"bytes"`
	FileBytes int64     `json:"file_bytes"`
	Hits      int64     `json:"hits"`
	Misses    int64     `json:"misses"`
	SavedUSD  float64   `json:"saved_usd"`
	Oldest    time.Time `json:"oldest,omitzero"`
}

// CacheCleared is the answer of cache clear.
type CacheCleared struct {
	Removed int `json:"removed"`
}

var (
	RouteCacheShow  = Route{"GET", "/v1/cache"}
	RouteCacheClear = Route{"DELETE", "/v1/cache"}
)

func (c *Client) CacheShow() (Cache, error) {
	var out Cache
	if err := c.call(RouteCacheShow, nil, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

// CacheClear removes the entries older than olderDays (all when 0) of
// backend (all when "").
func (c *Client) CacheClear(olderDays float64, backend string) (CacheCleared, error) {
	query := url.Values{}
	if olderDays > 0 {
		query.Set("older", strconv.FormatFloat(olderDays, 'f', -1, 64))
	}
	if backend != "" {
		query.Set("backend", backend)
	}
	var out CacheCleared
	if err := c.call(RouteCacheClear, nil, query, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

// Operation is one row of the operations list: a model round, a tool call,
// a file operation or a process run of a run.
type Operation struct {
	Sequence    int       `json:"seq"`
	Turn        int       `json:"turn"`
	Kind        string    `json:"kind"`
	Start       time.Time `json:"start"`
	DurationNS  int64     `json:"duration_ns"`
	Model       string    `json:"model,omitempty"`
	Status      int       `json:"status,omitempty"`
	TokensIn    int       `json:"tokens_in,omitempty"`
	TokensOut   int       `json:"tokens_out,omitempty"`
	CostUSD     float64   `json:"cost_usd,omitempty"`
	Cache       string    `json:"cache,omitempty"`
	ToolName    string    `json:"tool,omitempty"`
	Failed      bool      `json:"failed,omitempty"`
	FileOp      string    `json:"op,omitempty"`
	Path        string    `json:"path,omitempty"`
	Bytes       int64     `json:"bytes,omitempty"`
	Code        int       `json:"code,omitempty"`
	Command     string    `json:"command,omitempty"`
	ExitCode    int       `json:"exit_code,omitempty"`
	State       string    `json:"state,omitempty"`
	BeforeHash  string    `json:"before_hash,omitempty"`
	AfterHash   string    `json:"after_hash,omitempty"`
	DiffPresent bool      `json:"diff_available"`
	Revertible  bool      `json:"revertible"`
}

// EventsFilter narrows the log and the operations of a run.
type EventsFilter struct {
	After int
	Kinds []string
	Turn  int
	Limit int
}

func (f EventsFilter) query() url.Values {
	query := url.Values{}
	if f.After > 0 {
		query.Set("after", strconv.Itoa(f.After))
	}
	if len(f.Kinds) > 0 {
		query.Set("kind", strings.Join(f.Kinds, ","))
	}
	if f.Turn > 0 {
		query.Set("turn", strconv.Itoa(f.Turn))
	}
	if f.Limit > 0 {
		query.Set("limit", strconv.Itoa(f.Limit))
	}
	return query
}

var (
	RouteRunEvents        = Route{"GET", "/v1/runs/{run}/events"}
	RouteRunOperations    = Route{"GET", "/v1/runs/{run}/operations"}
	RouteRunOperationShow = Route{"GET", "/v1/runs/{run}/operations/{seq}"}
)

// RunEvents opens the log of a run as an NDJSON stream of agenttrace
// events. With follow the stream stays open until the run is done. The
// caller closes the body.
func (c *Client) RunEvents(run string, filter EventsFilter, follow bool) (io.ReadCloser, error) {
	query := filter.query()
	if follow {
		query.Set("follow", "1")
	}
	response, err := c.Send(Request{Route: RouteRunEvents, Values: []string{run}, Query: query})
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

func (c *Client) RunOperations(run string, filter EventsFilter) ([]Operation, error) {
	var out []Operation
	if err := c.call(RouteRunOperations, []string{run}, filter.query(), nil, listRead(&out)); err != nil {
		return out, err
	}
	return out, nil
}

// RunOperationShow is the full event of one operation, as raw JSON.
func (c *Client) RunOperationShow(run string, seq int) (json.RawMessage, error) {
	var out json.RawMessage
	if err := c.call(RouteRunOperationShow, []string{run, strconv.Itoa(seq)}, nil, nil, rawJSON{raw: &out}); err != nil {
		return out, err
	}
	return out, nil
}

// RevertRequest is the request of revert: before is run, turn:N or op:SEQ.
type RevertRequest struct {
	Before string   `json:"before"`
	Paths  []string `json:"paths,omitempty"`
	DryRun bool     `json:"dry_run,omitempty"`
	Force  bool     `json:"force,omitempty"`
}

// RevertChange is one file a revert writes or deletes, with its hash
// before and after ("absent" for no file).
type RevertChange struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// RevertResult is the answer of revert. HistoryEntry is the snapshot of
// the folder before the revert, so a revert is undone by reverting to it.
type RevertResult struct {
	Changes      []RevertChange `json:"changes"`
	DryRun       bool           `json:"dry_run"`
	TreeHash     string         `json:"tree_hash"`
	HistoryEntry string         `json:"history_entry"`
}

var (
	RouteRunOperationDiff = Route{"GET", "/v1/runs/{run}/operations/{seq}/diff"}
	RouteRunDiff          = Route{"GET", "/v1/runs/{run}/diff"}
	RouteRunRevert        = Route{"POST", "/v1/runs/{run}/revert"}
)

func (c *Client) textGet(route Route, values []string, query url.Values) (string, error) {
	response, err := c.Send(Request{Route: route, Values: values, Query: query})
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return string(body), err
}

// RunOperationDiff is the unified diff of one file op.
func (c *Client) RunOperationDiff(run string, seq int) (string, error) {
	return c.textGet(RouteRunOperationDiff, []string{run, strconv.Itoa(seq)}, nil)
}

// RunDiff is the unified diff of a run, or of turn when it is not 0, for
// the paths below path ("" for all).
func (c *Client) RunDiff(run string, turn int, path string) (string, error) {
	query := url.Values{}
	if turn > 0 {
		query.Set("turn", strconv.Itoa(turn))
	}
	if path != "" {
		query.Set("path", path)
	}
	return c.textGet(RouteRunDiff, []string{run}, query)
}

func (c *Client) RunRevert(run string, in RevertRequest) (RevertResult, error) {
	var out RevertResult
	if err := c.call(RouteRunRevert, []string{run}, nil, in, &out); err != nil {
		return out, err
	}
	return out, nil
}

// ReplayStart is the request of replay.
type ReplayStart struct {
	Executor string `json:"executor,omitempty"`
}

// CheckStart is the request of a determinism check.
type CheckStart struct {
	Executors []string `json:"executors,omitempty"`
	Repeats   int      `json:"repeats,omitempty"`
}

// CheckValues are the values one replay of one turn gives.
type CheckValues struct {
	Executor    string  `json:"executor"`
	Repeat      int     `json:"repeat"`
	Turn        int     `json:"turn"`
	ExitCode    int     `json:"exit_code"`
	StdoutHash  string  `json:"stdout_hash"`
	ReadThrough bool    `json:"read_through"`
	TreeHash    string  `json:"tree_hash,omitempty"`
	ChainHash   string  `json:"chain_hash,omitempty"`
	RecordHead  string  `json:"record_head,omitempty"`
	Same        bool    `json:"same"`
	FailureText string  `json:"message,omitempty"`
	Seconds     float64 `json:"seconds"`
}

// Check is a determinism check of a run: every turn replayed on each
// executor, repeats times, from its start snapshot in a scratch folder.
type Check struct {
	Identifier string        `json:"id"`
	Run        string        `json:"run"`
	State      string        `json:"state"`
	Executors  []string      `json:"executors"`
	Repeats    int           `json:"repeats"`
	Verdict    string        `json:"verdict,omitempty"`
	Original   []CheckValues `json:"original"`
	Results    []CheckValues `json:"results"`
	First      *ReplayDiffer `json:"first_difference,omitempty"`
	Created    time.Time     `json:"created"`
	Ended      time.Time     `json:"ended,omitzero"`
}

// Check states and verdicts.
const (
	CheckStateRunning = "running"
	CheckStateDone    = "done"
	CheckStateFailed  = "failed"
	VerdictSame       = "same"
	VerdictDiffers    = "differs"
)

var (
	RouteRunReplay = Route{"POST", "/v1/runs/{run}/replay"}
	RouteRunCheck  = Route{"POST", "/v1/runs/{run}/checks"}
	RouteCheckShow = Route{"GET", "/v1/checks/{check}"}
)

func (c *Client) RunReplay(run, executor string) (Run, error) {
	var out Run
	if err := c.call(RouteRunReplay, []string{run}, nil, ReplayStart{Executor: executor}, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunCheck(run string, in CheckStart) (Check, error) {
	var out Check
	if err := c.call(RouteRunCheck, []string{run}, nil, in, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) RunCheckShow(check string) (Check, error) {
	var out Check
	if err := c.call(RouteCheckShow, []string{check}, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

var (
	RouteRunExport = Route{"GET", "/v1/runs/{run}/export"}
	RouteRunImport = Route{"POST", "/v1/runs/import"}
)

// RunExport opens the tar export of a run. The caller closes it.
func (c *Client) RunExport(run string) (io.ReadCloser, error) {
	response, err := c.Send(Request{Route: RouteRunExport, Values: []string{run}})
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

// RunImport makes a new run, state imported, from an export.
func (c *Client) RunImport(archive io.Reader) (Run, error) {
	var out Run
	response, err := c.Send(Request{Route: RouteRunImport, Body: archive, ContentType: "application/x-tar"})
	if err != nil {
		return out, err
	}
	defer response.Body.Close()
	if err := jsoncodec.StreamDecode(response.Body, &out); err != nil {
		return out, err
	}
	return out, nil
}
