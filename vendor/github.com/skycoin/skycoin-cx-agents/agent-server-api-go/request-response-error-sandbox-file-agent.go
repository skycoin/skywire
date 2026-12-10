// Package agentserverapi holds the request and response types, the error
// codes, the routes and a Go client of the agent server HTTP API. The CLI
// and the web GUI both use it, so they send the same requests.
package agentserverapi

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ListenDefault is the address the server listens on by default.
const ListenDefault = "127.0.0.1:18090"

// BackendURLName is the backend URL the agents are given. It is a name,
// not a listener, so a tape recorded under the server replays under plain
// cx and under the existing tests.
const BackendURLName = "http://127.0.0.1:18080"

// StateFolderDefault is $XDG_DATA_HOME/agent-server, or
// ~/.local/share/agent-server.
func StateFolderDefault() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "agent-server")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "agent-server"
	}
	return filepath.Join(home, ".local", "share", "agent-server")
}

// TokenFileDefault is the API token file of the default data folder.
func TokenFileDefault() string {
	return filepath.Join(StateFolderDefault(), "api.token")
}

// Error codes. They are fixed for life and never reused.
const (
	CodeRequestInvalid     = "request_invalid"
	CodeTokenMissing       = "token_missing"
	CodeOriginRefused      = "origin_refused"
	CodeHostRefused        = "host_refused"
	CodeSandboxNotFound    = "sandbox_not_found"
	CodeAgentNotFound      = "agent_not_found"
	CodeRunNotFound        = "run_not_found"
	CodeOperationNotFound  = "operation_not_found"
	CodeBackendNotFound    = "backend_not_found"
	CodeFileNotFound       = "file_not_found"
	CodeCheckNotFound      = "check_not_found"
	CodeSandboxExists      = "sandbox_exists"
	CodeSandboxBusy        = "sandbox_busy"
	CodeRunStateInvalid    = "run_state_invalid"
	CodeRevertConflict     = "revert_conflict"
	CodeHistoryOff         = "history_off"
	CodePathInvalid        = "path_invalid"
	CodePolicyRefused      = "policy_refused"
	CodeBackingUnsupported = "backing_unsupported"
	CodeCostLimit          = "cost_limit"
	CodeRunLimit           = "run_limit"
	CodeBackendFailed      = "backend_failed"
	CodeImportInvalid      = "import_invalid"
	CodeTooLarge           = "too_large"
	CodeServerFailed       = "server_failed"
)

// CodeStatus is the HTTP status of each error code.
var CodeStatus = map[string]int{
	CodeRequestInvalid:     400,
	CodeTokenMissing:       401,
	CodeOriginRefused:      403,
	CodeHostRefused:        403,
	CodeSandboxNotFound:    404,
	CodeAgentNotFound:      404,
	CodeRunNotFound:        404,
	CodeOperationNotFound:  404,
	CodeBackendNotFound:    404,
	CodeFileNotFound:       404,
	CodeCheckNotFound:      404,
	CodeSandboxExists:      409,
	CodeSandboxBusy:        409,
	CodeRunStateInvalid:    409,
	CodeRevertConflict:     409,
	CodeHistoryOff:         409,
	CodePathInvalid:        400,
	CodePolicyRefused:      422,
	CodeBackingUnsupported: 422,
	CodeCostLimit:          402,
	CodeRunLimit:           503,
	CodeBackendFailed:      502,
	CodeImportInvalid:      400,
	CodeTooLarge:           413,
	CodeServerFailed:       500,
}

// Error is the body of every failed request.
type Error struct {
	Code      string `json:"code"`
	ErrorText string `json:"message"`
	Status    int    `json:"-"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.ErrorText)
}

// ErrorMake builds an Error with the status of its code.
func ErrorMake(code, format string, args ...any) *Error {
	status, known := CodeStatus[code]
	if !known {
		status = 500
	}
	return &Error{Code: code, ErrorText: fmt.Sprintf(format, args...), Status: status}
}

// Server is the answer of GET /v1/server.
type Server struct {
	Version     string   `json:"version"`
	AgentsDir   string   `json:"agents_dir"`
	CX          string   `json:"cx"`
	CXVersion   string   `json:"cx_version"`
	Executors   []string `json:"executors"`
	CXFeatures  []string `json:"cx_features"`
	StateFolder string   `json:"data_dir"`
	Listen      string   `json:"listen"`
	RunsActive  int      `json:"runs_active"`
	CacheBytes  int64    `json:"cache_bytes"`
	// ExecutionMode is where the agents run, ExecutionModeHost for every
	// server (agent-execution-modes-guide.txt).
	ExecutionMode string `json:"execution_mode"`
	// TurnRunner is process (a cx process per turn) or in-process.
	TurnRunner string `json:"turn_runner"`
	RunsMost   int    `json:"runs_most"`
	Hostname   string `json:"hostname"`
	Platform   string `json:"platform"`
	// MemoryBytes is the memory the server process holds from the system,
	// HeapBytes the part in live Go objects.
	MemoryBytes int64 `json:"memory_bytes"`
	HeapBytes   int64 `json:"heap_bytes"`
	// DiskFreeBytes is the free space of the data folder's file system,
	// -1 where the server cannot read it.
	DiskFreeBytes int64 `json:"disk_free_bytes"`
}

// ExecutionModeHost and ExecutionModeBrowser name the two execution modes.
const (
	ExecutionModeHost    = "host"
	ExecutionModeBrowser = "browser"
)

// Backend is one model backend of the backends file. The key is never in
// it, only whether one was read.
type Backend struct {
	BackendName string `json:"name"`
	Provider    string `json:"provider"`
	Upstream    string `json:"upstream"`
	Model       string `json:"model"`
	KeyPresent  bool   `json:"key_present"`
	PricesKnown bool   `json:"prices_known"`
	ReplyLimit  int    `json:"max_reply_tokens,omitempty"`
	Reasoning   string `json:"reasoning,omitempty"`
}

// Sandbox backings, profiles and history levels.
const (
	BackingOS             = "os"
	BackingMemory         = "memory"
	ProfileTest           = "test"
	ProfileDesktop        = "desktop"
	HistoryOff            = "off"
	HistorySnapshots      = "snapshots"
	HistoryOperations     = "operations"
	HistoryBytesDefault   = 256 << 20
	SandboxStateIdle      = "idle"
	SandboxStateBusy      = "busy"
	FileKindFile          = "file"
	FileKindDirectory     = "dir"
	SandboxNameLengthMost = 64
)

// SandboxCreate is the request of POST /v1/sandboxes.
type SandboxCreate struct {
	SandboxName  string `json:"name"`
	Backing      string `json:"backing,omitempty"`
	Profile      string `json:"profile,omitempty"`
	Policy       string `json:"policy,omitempty"`
	History      string `json:"history,omitempty"`
	HistoryBytes int64  `json:"history_bytes,omitempty"`
	CacheScope   string `json:"cache_scope,omitempty"`
	From         string `json:"from,omitempty"`
	FromRun      string `json:"from_run,omitempty"`
	Turn         int    `json:"turn,omitempty"`
}

// Sandbox is a folder an agent runs in, with its settings.
type Sandbox struct {
	SandboxName      string    `json:"name"`
	Folder           string    `json:"folder,omitempty"`
	Backing          string    `json:"backing"`
	Profile          string    `json:"profile"`
	Policy           string    `json:"policy,omitempty"`
	PolicyHash       string    `json:"policy_hash,omitempty"`
	History          string    `json:"history"`
	HistoryBytes     int64     `json:"history_bytes"`
	HistoryBytesUsed int64     `json:"history_bytes_used"`
	CacheScope       string    `json:"cache_scope"`
	State            string    `json:"state"`
	ActiveRun        string    `json:"active_run,omitempty"`
	Runs             []string  `json:"runs"`
	Files            int       `json:"files"`
	Bytes            int64     `json:"bytes"`
	TreeHash         string    `json:"tree_hash,omitempty"`
	Created          time.Time `json:"created"`
}

// SandboxDeleted is the answer of DELETE /v1/sandboxes/NAME.
type SandboxDeleted struct {
	Deleted     bool `json:"deleted"`
	RunsDeleted int  `json:"runs_deleted"`
}

// FileEntry is one file or folder below spiffs/.
type FileEntry struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Bytes int64  `json:"bytes"`
	Hash  string `json:"hash,omitempty"`
}

// FileWritten is the answer of a file write.
type FileWritten struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Hash  string `json:"hash"`
}

// Deleted is the answer of a delete with nothing more to say.
type Deleted struct {
	Deleted bool `json:"deleted"`
}

// Agent is one agent folder the server can run.
type Agent struct {
	AgentName string   `json:"name"`
	Version   string   `json:"version"`
	Commit    string   `json:"commit,omitempty"`
	TreeHash  string   `json:"tree_hash"`
	Tools     []string `json:"tools"`
	CodeTools []string `json:"code_tools"`
	Arguments []string `json:"arguments"`
	CXTested  string   `json:"cx_tested"`
	Readme    string   `json:"readme,omitempty"`
}
