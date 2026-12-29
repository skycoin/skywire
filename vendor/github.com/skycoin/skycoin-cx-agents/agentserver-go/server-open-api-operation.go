package agentserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	modelstub "github.com/skycoin/skycoin-cx-agents/modelstub-go"
)

// stateFolderLayoutVersionText is the version of the data folder layout in server.txt.
const stateFolderLayoutVersionText = "1"

type server struct {
	options     serverOptions
	stateFolder string
	agentsDir   string
	cxPath      string
	cxVersion   string
	cxWasm      string
	// cxFeatures are the T55 and trace flags cx has (T58k).
	cxFeatures   map[string]bool
	listen       string
	listenHost   string
	token        string
	allowOrigins map[string]bool
	agents       map[string]api.Agent
	agentNames   []string
	version      string

	// mu guards the sandbox and run state below.
	mu sync.Mutex
	// sandboxRuns names the active run of each busy sandbox.
	sandboxRuns map[string]string
	// runs holds every run loaded since start.
	runs map[string]*run

	backends     map[string]*backendConfig
	backendNames []string
	// clientBinary is this program, the run client of every run.
	clientBinary string
	// turnRunner runs the cx program of each turn, see -turn-runner.
	turnRunner turnRunner
	// caches are the open model caches by file path.
	// stamps are the file stamps of the last snapshot of each sandbox.
	stampsMu sync.Mutex
	stamps   map[string]map[string]fileStamp
	// logs are the open logs of runs with a turn in its process.
	// checks are the determinism checks started since the server started.
	checks   map[string]*api.Check
	logsMu   sync.Mutex
	logs     map[string]*runLog
	cachesMu sync.Mutex
	caches   map[string]*modelCache
	// stubAttemptCounter counts the requests a stub backend got in each run.
	stubAttemptCounter modelstub.RequestAttemptCounter
	// runIDLast is the greatest run id made or found in the runs folder,
	// which is read once, when runIDLastRead is still false.
	runIDMu       sync.Mutex
	runIDLast     string
	runIDLastRead bool
}

func serverOpen(options serverOptions) (*server, error) {
	s := &server{options: options, sandboxRuns: map[string]string{}, runs: map[string]*run{}, caches: map[string]*modelCache{}, stamps: map[string]map[string]fileStamp{}, logs: map[string]*runLog{}, checks: map[string]*api.Check{}, allowOrigins: map[string]bool{}}
	var err error
	if s.stateFolder, err = filepath.Abs(options.stateFolder); err != nil {
		return nil, err
	}
	if err := s.stateFolderPrepare(); err != nil {
		return nil, err
	}
	if s.token, err = tokenLoad(filepath.Join(s.stateFolder, "api.token"), options.tokenRotate); err != nil {
		return nil, err
	}
	for _, origin := range strings.Split(options.allowOrigin, ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			s.allowOrigins[origin] = true
		}
	}
	s.agentsDir = options.agentsDir
	if s.agentsDir == "" {
		if s.agentsDir, err = agentsDirFind(); err != nil {
			if s.agentsDir, err = s.agentsBuiltInWrite(); err != nil {
				return nil, err
			}
		}
	}
	if s.agentsDir, err = filepath.Abs(s.agentsDir); err != nil {
		return nil, err
	}
	if err := s.agentsLoad(); err != nil {
		return nil, err
	}
	if err := s.cxFind(); err != nil {
		return nil, err
	}
	if s.turnRunner, err = turnRunnerMake(options.turnRunnerKind, s.cxPath); err != nil {
		return nil, err
	}
	s.version = serverVersion()
	if err := s.backendsLoad(); err != nil {
		return nil, err
	}
	if s.clientBinary, err = os.Executable(); err != nil {
		return nil, err
	}
	if err := s.runsRecover(); err != nil {
		return nil, err
	}
	if err := s.sandboxDefaultEnsure(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *server) stateFolderPrepare() error {
	if err := os.MkdirAll(s.stateFolder, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(s.stateFolder, 0o700); err != nil {
		return err
	}
	for _, dir := range []string{"objects", "snapshots", "cache", "sandboxes", "runs", "checks"} {
		if err := os.MkdirAll(filepath.Join(s.stateFolder, dir), 0o700); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(filepath.Join(s.stateFolder, "scratch")); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(s.stateFolder, "scratch"), 0o700); err != nil {
		return err
	}
	serverFile := filepath.Join(s.stateFolder, "server.txt")
	existing, err := settingsRead(serverFile)
	if err == nil {
		if format := existing.getText("format"); format != stateFolderLayoutVersionText {
			return fmt.Errorf("data folder %s has format %q, this server reads %q", s.stateFolder, format, stateFolderLayoutVersionText)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return settingsWrite(serverFile, settingsMake().set("format", stateFolderLayoutVersionText).setTime("created", time.Now()).set("server_version", serverVersion()))
}

// tokenLoad reads the API token, or writes a new one of 32 random bytes in
// hex. It refuses a token file that group or others can read.
func tokenLoad(path string, rotate bool) (string, error) {
	if !rotate {
		tokenFileStat, err := os.Stat(path)
		if err == nil {
			if tokenFileStat.Mode().Perm()&0o077 != 0 {
				return "", fmt.Errorf("%s is readable by group or others (mode %v), chmod 600 it", path, tokenFileStat.Mode().Perm())
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			if token := strings.TrimSpace(string(content)); token != "" {
				return token, nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	token, err := randomHex(32)
	if err != nil {
		return "", err
	}
	return token, fileWriteAtomic(path, []byte(token+"\n"))
}

func randomHex(n int) (string, error) {
	buffer := make([]byte, n)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func serverVersion() string {
	buildRecord, found := debug.ReadBuildInfo()
	if !found {
		return "unknown"
	}
	version := buildRecord.Main.Version
	for _, setting := range buildRecord.Settings {
		if setting.Key == "vcs.revision" && len(setting.Value) >= 12 {
			version += " " + setting.Value[:12]
		}
	}
	return version
}

// cxFind picks the cx binary and reads its version once.
func (s *server) cxFind() error {
	s.cxPath = s.options.cxPath
	if s.cxPath == "" {
		built := filepath.Join(s.agentsDir, "build", "microagents", "cx")
		if _, err := os.Stat(built); err == nil {
			s.cxPath = built
		} else if found, err := exec.LookPath("cx"); err == nil {
			s.cxPath = found
		} else if s.options.turnRunnerKind == turnRunnerKindEmbedded {
			s.cxVersion, s.cxFeatures = cxBuiltInRead()
			return nil
		} else {
			return errors.New("no cx found, run make cx, give -cx or use -turn-runner in-process")
		}
	}
	var err error
	if s.cxPath, err = filepath.Abs(s.cxPath); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, s.cxPath, "--version").Output()
	if err != nil {
		return fmt.Errorf("%s --version: %v", s.cxPath, err)
	}
	s.cxVersion = strings.TrimSpace(string(output))
	s.cxFeatures = cxFeaturesRead(s.cxPath)
	s.cxWasm = s.options.cxWasm
	if s.cxWasm == "" {
		built := filepath.Join(s.agentsDir, "build", "microagents", "cx.wasm")
		if _, err := os.Stat(built); err == nil {
			s.cxWasm = built
		}
	}
	return nil
}

func (s *server) executors() []string {
	executors := []string{"auto", "old", "vm"}
	if s.cxWasm != "" {
		executors = append(executors, "wasm")
	}
	return executors
}

func (s *server) close() {
	s.cachesMu.Lock()
	defer s.cachesMu.Unlock()
	for _, c := range s.caches {
		c.close()
	}
}

// apiOperation is an API operation that returns its error, which the wrapper
// writes as the API error body.
type apiOperation func(w http.ResponseWriter, r *http.Request) error

func (h apiOperation) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	err := h(w, r)
	if err == nil {
		return
	}
	var apiError *api.Error
	if !errors.As(err, &apiError) {
		apiError = api.ErrorMake(api.CodeServerFailed, "%v", err)
	}
	errorWrite(w, apiError)
}

func errorWrite(w http.ResponseWriter, apiError *api.Error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(apiError.Status)
	json.NewEncoder(w).Encode(apiError)
}

func jsonWrite(w http.ResponseWriter, status int, jsonValue any) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(jsonValue)
}

// jsonRead decodes a request body of at most 1 MiB and refuses unknown
// fields, so a misspelled option is an error and not a silent default.
func jsonRead(r *http.Request, jsonValue any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(jsonValue); err != nil {
		return api.ErrorMake(api.CodeRequestInvalid, "request body: %v", err)
	}
	return nil
}

func (s *server) mux() *http.ServeMux {
	mux := http.NewServeMux()
	routes := map[api.Route]apiOperation{
		api.RouteServerShow:       s.serverShow,
		api.RouteBackendList:      s.backendList,
		api.RouteSandboxCreate:    s.sandboxCreate,
		api.RouteSandboxList:      s.sandboxList,
		api.RouteSandboxShow:      s.sandboxShow,
		api.RouteSandboxDelete:    s.sandboxDelete,
		api.RouteFileList:         s.fileList,
		api.RouteFileRead:         s.fileRead,
		api.RouteFileWrite:        s.fileWrite,
		api.RouteFileDelete:       s.fileDelete,
		api.RouteAgentList:        s.agentList,
		api.RouteAgentShow:        s.agentShow,
		api.RouteRunStart:         s.runStart,
		api.RouteRunList:          s.runList,
		api.RouteRunShow:          s.runShow,
		api.RouteRunDelete:        s.runDelete,
		api.RouteRunSend:          s.runSend,
		api.RouteRunStop:          s.runStop,
		api.RouteRunPause:         s.runPause,
		api.RouteRunResume:        s.runResume,
		api.RouteCacheShow:        s.cacheShow,
		api.RouteCacheClear:       s.cacheClear,
		api.RouteRunEvents:        s.runEvents,
		api.RouteRunOperations:    s.runOperations,
		api.RouteRunOperationShow: s.runOperationShow,
		api.RouteRunOperationDiff: s.runOperationDiff,
		api.RouteRunDiff:          s.runDiff,
		api.RouteRunRevert:        s.runRevert,
		api.RouteRunReplay:        s.runReplay,
		api.RouteRunCheck:         s.runCheck,
		api.RouteCheckShow:        s.checkShow,
		api.RouteRunExport:        s.runExport,
		api.RouteRunImport:        s.runImport,
		api.RouteRunClientPost:    s.runClientPost,
		api.RouteRunClientTool:    s.runClientTool,
		api.RouteRunClientHead:    s.runClientHead,
	}
	for route, routeEndpoint := range routes {
		mux.Handle(route.Pattern(), routeEndpoint)
	}
	mux.Handle("GET /", s.webguiServe())
	return mux
}

func (s *server) serverShow(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	active := len(s.sandboxRuns)
	s.mu.Unlock()
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	hostname, _ := os.Hostname()
	return jsonWrite(w, http.StatusOK, api.Server{
		ExecutionMode: api.ExecutionModeHost,
		TurnRunner:    s.options.turnRunnerKind,
		RunsMost:      s.options.maxRuns,
		Hostname:      hostname,
		Platform:      runtime.GOOS + "/" + runtime.GOARCH,
		MemoryBytes:   int64(memory.Sys),
		HeapBytes:     int64(memory.HeapAlloc),
		DiskFreeBytes: diskFreeBytes(s.stateFolder),
		Version:       s.version,
		AgentsDir:     s.agentsDir,
		CX:            s.cxPath,
		CXVersion:     s.cxVersion,
		Executors:     s.executors(),
		CXFeatures:    s.cxFeatureList(),
		StateFolder:   s.stateFolder,
		Listen:        s.listen,
		RunsActive:    active,
		CacheBytes:    s.cacheFileBytes(),
	})
}

// cacheFileBytes is the size of the shared model cache file.
func (s *server) cacheFileBytes() int64 {
	cacheFileStat, err := os.Stat(filepath.Join(s.stateFolder, "cache", "model.bolt"))
	if err != nil {
		return 0
	}
	return cacheFileStat.Size()
}
