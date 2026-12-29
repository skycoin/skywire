package agentserver

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// run is a run held in memory: its record and, while a turn is in its
// process, the live parts. s.mu guards every field.
type run struct {
	record api.Run
	// token is the run token of the turn in its process, "" otherwise.
	token string
	// turn is the live state of the turn in its process, nil otherwise.
	turn *turnLive
	// updated is the time of the last change, for run list.
	updated time.Time
	// changed is closed and replaced on every change, so a follower wakes.
	changed chan struct{}
	// pauseAsked makes the next host boundary of the turn hold.
	pauseAsked bool
	// stopAsked ends the turn at its next host boundary.
	stopAsked bool
	// release is open while a request of the turn is held, closed to let
	// it go.
	release chan struct{}
}

func (r *run) changeSignal() {
	r.updated = time.Now()
	close(r.changed)
	r.changed = make(chan struct{})
}

// runIDMake returns a run id that sorts after every run id made before it,
// so the name order of the runs folder is the order the runs were made in.
// A run in the second of the last id takes the last id's suffix plus one.
func (s *server) runIDMake(now time.Time) (string, error) {
	s.runIDMu.Lock()
	defer s.runIDMu.Unlock()
	if !s.runIDLastRead {
		entries, err := os.ReadDir(filepath.Join(s.stateFolder, "runs"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		for _, e := range entries {
			if runIDPattern.MatchString(e.Name()) && e.Name() > s.runIDLast {
				s.runIDLast = e.Name()
			}
		}
		s.runIDLastRead = true
	}
	randomText, err := randomHex(2)
	if err != nil {
		return "", err
	}
	random, err := strconv.ParseUint(randomText, 16, 16)
	if err != nil {
		return "", err
	}
	// The first suffix of a second stays below 8000 to leave room for the
	// runs made after it in the same second.
	stamp, suffix := now.UTC().Format(runIDStampLayout), random&0x7fff
	if runIdentifier := fmt.Sprintf("r-%s-%04x", stamp, suffix); runIdentifier <= s.runIDLast {
		lastSuffix, err := strconv.ParseUint(s.runIDLast[18:], 16, 16)
		if err != nil {
			return "", err
		}
		stamp, suffix = s.runIDLast[2:17], lastSuffix+1
		if lastSuffix == 0xffff {
			lastTime, err := time.Parse(runIDStampLayout, stamp)
			if err != nil {
				return "", err
			}
			stamp, suffix = lastTime.Add(time.Second).Format(runIDStampLayout), 0
		}
	}
	s.runIDLast = fmt.Sprintf("r-%s-%04x", stamp, suffix)
	return s.runIDLast, nil
}

const runIDStampLayout = "20060102T150405"

var runIDPattern = regexp.MustCompile(`^r-[0-9]{8}T[0-9]{6}-[0-9a-f]{4}$`)

// runFind returns the run of runIdentifier, loading it from disk once.
func (s *server) runFind(runIdentifier string) (*run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runFindLocked(runIdentifier)
}

func (s *server) runFindLocked(runIdentifier string) (*run, error) {
	if r := s.runs[runIdentifier]; r != nil {
		return r, nil
	}
	if !runIDPattern.MatchString(runIdentifier) {
		return nil, api.ErrorMake(api.CodeRunNotFound, "no run %q", runIdentifier)
	}
	runRecord, err := s.runRead(runIdentifier)
	if errors.Is(err, os.ErrNotExist) {
		return nil, api.ErrorMake(api.CodeRunNotFound, "no run %q", runIdentifier)
	}
	if err != nil {
		return nil, err
	}
	r := &run{record: runRecord, changed: make(chan struct{})}
	if stat, err := os.Stat(filepath.Join(s.runDir(runIdentifier), "run.txt")); err == nil {
		r.updated = stat.ModTime()
	}
	s.runs[runIdentifier] = r
	return r, nil
}

// runSave writes run.txt. The turns are in turn-N.txt, written as each
// turn starts and ends.
func (s *server) runSave(r *run) error {
	i := r.record
	record := settingsMake().
		set("id", i.Identifier).
		set("sandbox", i.Sandbox).
		set("agent", i.Agent).
		set("agent_tree_hash", i.AgentTreeHash).
		set("cx_version", i.CXVersion).
		set("executor", i.Executor).
		set("mode", i.Mode).
		set("backend", i.Backend).
		set("model", i.Model).
		set("code_tools", strings.Join(i.CodeTools, ",")).
		set("cache", i.Cache).
		setFloat("max_cost_usd", i.MaxCostUSD).
		setInt("max_reply_tokens", int64(i.MaxReplyTokens)).
		set("reasoning", i.Reasoning).
		setInt("wall_seconds", int64(i.WallSeconds)).
		set("policy_hash", i.PolicyHash).
		set("state", i.State).
		set("reason", i.Reason).
		set("boundary", i.Boundary).
		setInt("turns", int64(len(i.Turns))).
		setTime("created", i.Created).
		setTime("started", i.Started).
		setTime("ended", i.Ended).
		set("replay_of", i.ReplayOf).
		set("clock", int64sJoin(i.Clock)).
		set("history_pruned", i.HistoryPruned).
		set("checks", strings.Join(i.Checks, ","))
	totalsSet(record, "total_", i.Totals)
	return settingsWrite(filepath.Join(s.runDir(i.Identifier), "run.txt"), record)
}

func totalsSet(record *settings, prefix string, t api.Totals) {
	record.setInt(prefix+"tokens_in", t.TokensIn).
		setInt(prefix+"tokens_out", t.TokensOut).
		setInt(prefix+"cache_read", t.CacheRead).
		setInt(prefix+"cache_write", t.CacheWrite).
		set(prefix+"cache_read_reported", strconv.FormatBool(t.CacheReadReported)).
		set(prefix+"cache_write_reported", strconv.FormatBool(t.CacheWriteReported)).
		setFloat(prefix+"cost_usd", t.CostUSD).
		setFloat(prefix+"cost_saved_usd", t.CostSavedUSD).
		set(prefix+"cost_unknown", strconv.FormatBool(t.CostUnknown)).
		setInt(prefix+"cache_hits", int64(t.CacheHits)).
		setInt(prefix+"cache_misses", int64(t.CacheMisses)).
		setInt(prefix+"rounds", int64(t.Rounds)).
		setInt(prefix+"tool_runs", int64(t.ToolRuns)).
		setFloat(prefix+"model_seconds", t.ModelSeconds).
		setFloat(prefix+"wall_seconds", t.WallSeconds)
}

func totalsGet(record *settings, prefix string) api.Totals {
	return api.Totals{
		TokensIn:   record.getInt(prefix + "tokens_in"),
		TokensOut:  record.getInt(prefix + "tokens_out"),
		CacheRead:  record.getInt(prefix + "cache_read"),
		CacheWrite: record.getInt(prefix + "cache_write"),
		// A record from before the flags holds a count above 0 only when it was reported.
		CacheReadReported:  record.getText(prefix+"cache_read_reported") == "true" || record.getInt(prefix+"cache_read") > 0,
		CacheWriteReported: record.getText(prefix+"cache_write_reported") == "true" || record.getInt(prefix+"cache_write") > 0,
		CostUSD:            record.getFloat(prefix + "cost_usd"),
		CostSavedUSD:       record.getFloat(prefix + "cost_saved_usd"),
		CostUnknown:        record.getText(prefix+"cost_unknown") == "true",
		CacheHits:          int(record.getInt(prefix + "cache_hits")),
		CacheMisses:        int(record.getInt(prefix + "cache_misses")),
		Rounds:             int(record.getInt(prefix + "rounds")),
		ToolRuns:           int(record.getInt(prefix + "tool_runs")),
		ModelSeconds:       record.getFloat(prefix + "model_seconds"),
		WallSeconds:        record.getFloat(prefix + "wall_seconds"),
	}
}

func totalsAdd(sum *api.Totals, t api.Totals) {
	sum.TokensIn += t.TokensIn
	sum.TokensOut += t.TokensOut
	sum.CacheRead += t.CacheRead
	sum.CacheWrite += t.CacheWrite
	sum.CacheReadReported = sum.CacheReadReported || t.CacheReadReported
	sum.CacheWriteReported = sum.CacheWriteReported || t.CacheWriteReported
	sum.CostUSD += t.CostUSD
	sum.CostSavedUSD += t.CostSavedUSD
	sum.CostUnknown = sum.CostUnknown || t.CostUnknown
	sum.CacheHits += t.CacheHits
	sum.CacheMisses += t.CacheMisses
	sum.Rounds += t.Rounds
	sum.ToolRuns += t.ToolRuns
	sum.ModelSeconds += t.ModelSeconds
	sum.WallSeconds += t.WallSeconds
}

func (s *server) turnSave(runIdentifier string, t api.Turn) error {
	record := settingsMake().
		setInt("n", int64(t.TurnIndex)).
		set("message_hash", hashHex([]byte(t.UserRequestText))).
		setTime("start", t.Start).
		setTime("end", t.End).
		setInt("exit_code", int64(t.ExitCode)).
		set("interrupted", strconv.FormatBool(t.Interrupted)).
		set("start_snapshot", t.StartSnapshot).
		set("end_snapshot", t.EndSnapshot).
		set("tape_hash", t.TapeHash).
		set("record_head", t.RecordHead)
	totalsSet(record, "", t.Totals)
	dir := s.runDir(runIdentifier)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("turn-%d.message.txt", t.TurnIndex)), []byte(t.UserRequestText), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("turn-%d.answer.txt", t.TurnIndex)), []byte(t.Answer), 0o600); err != nil {
		return err
	}
	return settingsWrite(filepath.Join(dir, fmt.Sprintf("turn-%d.txt", t.TurnIndex)), record)
}

func (s *server) runRead(runIdentifier string) (api.Run, error) {
	dir := s.runDir(runIdentifier)
	record, err := settingsRead(filepath.Join(dir, "run.txt"))
	if err != nil {
		return api.Run{}, err
	}
	i := api.Run{
		Identifier:     record.getText("id"),
		Sandbox:        record.getText("sandbox"),
		Agent:          record.getText("agent"),
		AgentTreeHash:  record.getText("agent_tree_hash"),
		CXVersion:      record.getText("cx_version"),
		Executor:       record.getText("executor"),
		Mode:           record.getText("mode"),
		Backend:        record.getText("backend"),
		Model:          record.getText("model"),
		CodeTools:      listSplit(record.getText("code_tools")),
		Cache:          record.getText("cache"),
		MaxCostUSD:     record.getFloat("max_cost_usd"),
		MaxReplyTokens: int(record.getInt("max_reply_tokens")),
		Reasoning:      record.getText("reasoning"),
		WallSeconds:    int(record.getInt("wall_seconds")),
		PolicyHash:     record.getText("policy_hash"),
		State:          record.getText("state"),
		Reason:         record.getText("reason"),
		Boundary:       record.getText("boundary"),
		Created:        record.getTime("created"),
		Started:        record.getTime("started"),
		Ended:          record.getTime("ended"),
		ReplayOf:       record.getText("replay_of"),
		Checks:         listSplit(record.getText("checks")),
		HistoryPruned:  record.getText("history_pruned"),
		Clock:          int64sSplit(record.getText("clock")),
		Totals:         totalsGet(record, "total_"),
	}
	for n := 1; n <= int(record.getInt("turns")); n++ {
		t, err := s.turnRead(runIdentifier, n)
		if err != nil {
			return api.Run{}, err
		}
		i.Turns = append(i.Turns, t)
	}
	if i.Turns == nil {
		i.Turns = []api.Turn{}
	}
	if i.Mode == api.ModeReplay {
		i.Replay = s.replayRead(runIdentifier)
	}
	return i, nil
}

func (s *server) turnRead(runIdentifier string, n int) (api.Turn, error) {
	dir := s.runDir(runIdentifier)
	record, err := settingsRead(filepath.Join(dir, fmt.Sprintf("turn-%d.txt", n)))
	if err != nil {
		return api.Turn{}, err
	}
	userRequestBytes, _ := os.ReadFile(filepath.Join(dir, fmt.Sprintf("turn-%d.message.txt", n)))
	answer, _ := os.ReadFile(filepath.Join(dir, fmt.Sprintf("turn-%d.answer.txt", n)))
	return api.Turn{
		TurnIndex:       n,
		UserRequestText: string(userRequestBytes),
		Answer:          string(answer),
		Start:           record.getTime("start"),
		End:             record.getTime("end"),
		ExitCode:        int(record.getInt("exit_code")),
		Interrupted:     record.getText("interrupted") == "true",
		StartSnapshot:   record.getText("start_snapshot"),
		EndSnapshot:     record.getText("end_snapshot"),
		TapeHash:        record.getText("tape_hash"),
		RecordHead:      record.getText("record_head"),
		Totals:          totalsGet(record, ""),
	}, nil
}

func listSplit(text string) []string {
	if text == "" {
		return []string{}
	}
	return strings.Split(text, ",")
}

// runCopy is a copy of a run's record that a handler can encode without
// the lock.
func runCopy(r *run) api.Run {
	runRecord := r.record
	runRecord.Turns = append([]api.Turn{}, r.record.Turns...)
	runRecord.CodeTools = append([]string{}, r.record.CodeTools...)
	runRecord.Checks = append([]string{}, r.record.Checks...)
	if r.turn != nil && r.turn.turnIndex <= len(runRecord.Turns) {
		runRecord.Turns[r.turn.turnIndex-1].Totals = r.turn.totals
	}
	return runRecord
}

func (s *server) runStart(w http.ResponseWriter, r *http.Request) error {
	var request api.RunStart
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	runRecord, err := s.runStartCheck(request)
	if err != nil {
		return err
	}
	now := time.Now()
	if runRecord.Identifier, err = s.runIDMake(now); err != nil {
		return err
	}
	runRecord.Created = now
	runRecord.State = api.RunStateStarting
	runRecord.Turns = []api.Turn{}
	runRecord.Checks = []string{}
	if err := os.MkdirAll(s.runDir(runRecord.Identifier), 0o700); err != nil {
		return err
	}
	s.mu.Lock()
	if err := s.runSlotTakeLocked(runRecord.Sandbox, runRecord.Identifier); err != nil {
		s.mu.Unlock()
		os.RemoveAll(s.runDir(runRecord.Identifier))
		return err
	}
	live := &run{record: runRecord, changed: make(chan struct{}), updated: now}
	s.runs[runRecord.Identifier] = live
	if err := s.runSave(live); err != nil {
		s.runSlotFreeLocked(runRecord.Sandbox)
		s.mu.Unlock()
		return err
	}
	n, err := s.turnBeginLocked(live, request.UserRequestText, request.Images)
	answer := runCopy(live)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	go s.turnRun(live, n)
	return jsonWrite(w, http.StatusCreated, answer)
}

// runStartCheck checks a run start request and fills in its defaults.
func (s *server) runStartCheck(request api.RunStart) (api.Run, error) {
	sandboxSettings, err := s.sandboxSettingsRead(request.Sandbox)
	if err != nil {
		return api.Run{}, err
	}
	if err := s.cxPolicyCheck(request.Sandbox, ""); err != nil {
		return api.Run{}, err
	}
	if request.Agent == "" {
		request.Agent = api.AgentNameDefault
	}
	agent, found := s.agents[request.Agent]
	if !found {
		return api.Run{}, api.ErrorMake(api.CodeAgentNotFound, "no agent %q", request.Agent)
	}
	if strings.TrimSpace(request.UserRequestText) == "" {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "message is empty")
	}
	if err := imagesCheck(request.Images); err != nil {
		return api.Run{}, err
	}
	runRecord := api.Run{
		Sandbox:        request.Sandbox,
		Agent:          request.Agent,
		AgentTreeHash:  agent.TreeHash,
		CXVersion:      s.cxVersion,
		Executor:       request.Executor,
		Mode:           request.Mode,
		Backend:        request.Backend,
		Model:          request.Model,
		CodeTools:      request.CodeTools,
		Cache:          request.Cache,
		MaxCostUSD:     api.MaxCostUSDDefault,
		MaxReplyTokens: request.MaxReplyTokens,
		Reasoning:      request.Reasoning,
		WallSeconds:    request.WallSeconds,
		Clock:          request.Clock,
		PolicyHash:     sandboxSettings.getText("policy_hash"),
	}
	if runRecord.Mode == "" {
		runRecord.Mode = api.ModeRecord
	}
	if runRecord.Mode != api.ModeRecord && runRecord.Mode != api.ModeLive {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "mode %q is not record or live (replay is its own operation)", runRecord.Mode)
	}
	if runRecord.Executor == "" {
		runRecord.Executor = api.ExecutorAuto
	}
	if runRecord.Executor != api.ExecutorAuto && runRecord.Executor != api.ExecutorOld && runRecord.Executor != api.ExecutorVM {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "executor %q is not auto, old or vm (wasm only replays)", runRecord.Executor)
	}
	if runRecord.Cache == "" {
		runRecord.Cache = api.CacheUse
	}
	if runRecord.Cache != api.CacheUse && runRecord.Cache != api.CacheRefresh && runRecord.Cache != api.CacheOff {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "cache %q is not use, refresh or off", runRecord.Cache)
	}
	if runRecord.WallSeconds == 0 {
		runRecord.WallSeconds = api.WallSecondsMost
	}
	if runRecord.WallSeconds < 0 || runRecord.WallSeconds > 24*3600 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "wall_seconds %d is out of range", runRecord.WallSeconds)
	}
	if runRecord.MaxReplyTokens < 0 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "max_reply_tokens is negative")
	}
	switch runRecord.Reasoning {
	case "", "off", "low", "default":
	default:
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "reasoning %q is not off, low or default", runRecord.Reasoning)
	}
	if runRecord.CodeTools == nil {
		runRecord.CodeTools = []string{}
	}
	for _, toolName := range runRecord.CodeTools {
		if toolName == "check" {
			return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "the check tool needs the task checks of codingbench, the server runs run_cx only")
		}
		if !containsString(agent.CodeTools, toolName) {
			return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "agent %s has no code tool %q", agent.AgentName, toolName)
		}
	}
	backend, err := s.backendFind(runRecord.Backend)
	if err != nil {
		return api.Run{}, err
	}
	runRecord.Backend = backend.BackendName
	if runRecord.Model == "" {
		runRecord.Model = backend.Model
	}
	if request.MaxCostUSD != nil {
		runRecord.MaxCostUSD = *request.MaxCostUSD
	}
	if runRecord.MaxCostUSD < 0 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "max_cost_usd is negative")
	}
	if !backend.PricesKnown && runRecord.MaxCostUSD > 0 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "backend %s has no known price, so a cost limit cannot hold; give max_cost_usd 0 to run with no limit", backend.BackendName)
	}
	if err := s.policyCheck(request.Sandbox, runRecord); err != nil {
		return api.Run{}, err
	}
	return runRecord, nil
}

func containsString(list []string, candidateText string) bool {
	for _, listedText := range list {
		if listedText == candidateText {
			return true
		}
	}
	return false
}

// runSlotTakeLocked marks the sandbox busy with the run, within the run
// limit.
func (s *server) runSlotTakeLocked(sandbox, runIdentifier string) error {
	if active := s.sandboxRuns[sandbox]; active != "" {
		return api.ErrorMake(api.CodeSandboxBusy, "sandbox %q has the active run %s", sandbox, active)
	}
	if len(s.sandboxRuns) >= s.options.maxRuns {
		return api.ErrorMake(api.CodeRunLimit, "%d runs are active, the most -max-runs allows", len(s.sandboxRuns))
	}
	s.sandboxRuns[sandbox] = runIdentifier
	return nil
}

func (s *server) runSlotFreeLocked(sandbox string) {
	delete(s.sandboxRuns, sandbox)
}

func (s *server) runList(w http.ResponseWriter, r *http.Request) error {
	query := r.URL.Query()
	limit, _ := strconv.Atoi(query.Get("limit"))
	entries, err := os.ReadDir(filepath.Join(s.stateFolder, "runs"))
	if err != nil {
		return err
	}
	var runIdentifiers []string
	for _, e := range entries {
		if e.IsDir() && runIDPattern.MatchString(e.Name()) {
			runIdentifiers = append(runIdentifiers, e.Name())
		}
	}
	sort.Strings(runIdentifiers)
	answers := []api.RunSummary{}
	for _, runIdentifier := range runIdentifiers {
		if after := query.Get("after"); after != "" && runIdentifier <= after {
			continue
		}
		found, err := s.runFind(runIdentifier)
		if err != nil {
			continue
		}
		s.mu.Lock()
		i := found.record
		summary := api.RunSummary{Identifier: i.Identifier, Sandbox: i.Sandbox, Agent: i.Agent, Mode: i.Mode, State: i.State, Turns: len(i.Turns),
			TokensIn: i.Totals.TokensIn, TokensOut: i.Totals.TokensOut, CostUSD: i.Totals.CostUSD, Created: i.Created, Updated: found.updated}
		s.mu.Unlock()
		if (query.Get("sandbox") != "" && summary.Sandbox != query.Get("sandbox")) ||
			(query.Get("agent") != "" && summary.Agent != query.Get("agent")) ||
			(query.Get("state") != "" && summary.State != query.Get("state")) {
			continue
		}
		answers = append(answers, summary)
		if limit > 0 && len(answers) >= limit {
			break
		}
	}
	return jsonWrite(w, http.StatusOK, answers)
}

func (s *server) runShow(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	s.mu.Lock()
	answer := runCopy(found)
	s.mu.Unlock()
	return jsonWrite(w, http.StatusOK, answer)
}

func (s *server) runDelete(w http.ResponseWriter, r *http.Request) error {
	runIdentifier := r.PathValue("run")
	s.mu.Lock()
	found, err := s.runFindLocked(runIdentifier)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if api.RunActive(found.record.State) {
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, stop it first", runIdentifier, found.record.State)
	}
	delete(s.runs, runIdentifier)
	s.mu.Unlock()
	if err := os.RemoveAll(s.runDir(runIdentifier)); err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, api.Deleted{Deleted: true})
}

func (s *server) runSend(w http.ResponseWriter, r *http.Request) error {
	var request api.RunSend
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	if strings.TrimSpace(request.UserRequestText) == "" {
		return api.ErrorMake(api.CodeRequestInvalid, "message is empty")
	}
	if err := imagesCheck(request.Images); err != nil {
		return err
	}
	s.mu.Lock()
	found, err := s.runFindLocked(r.PathValue("run"))
	if err != nil {
		s.mu.Unlock()
		return err
	}
	switch found.record.State {
	case api.RunStateIdle, api.RunStateStopped, api.RunStateFailed:
	case api.RunStatePaused, api.RunStatePausing, api.RunStateCheckpointed:
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, resume it first and then send the message (Resume in the GUI, or agent-server-cli run resume %s)", found.record.Identifier, found.record.State, found.record.Identifier)
	case api.RunStateRunning:
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is running, send the message when its turn has ended", found.record.Identifier)
	default:
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, a message needs it idle", found.record.Identifier, found.record.State)
	}
	if found.record.Mode == api.ModeReplay {
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is a replay", found.record.Identifier)
	}
	if err := s.runSlotTakeLocked(found.record.Sandbox, found.record.Identifier); err != nil {
		s.mu.Unlock()
		return err
	}
	n, err := s.turnBeginLocked(found, request.UserRequestText, request.Images)
	answer := api.RunSent{Turn: n, Run: runCopy(found)}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	go s.turnRun(found, n)
	return jsonWrite(w, http.StatusOK, answer)
}

// policyCheck refuses a run the sandbox's profile and policy do not allow.
// Until cx has --policy (T55d) the profile maps onto --enable, and every
// profile allows the file, net and osproc libraries the agents need.
func (s *server) policyCheck(sandbox string, runRecord api.Run) error {
	return nil
}

func int64sJoin(values []int64) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strconv.FormatInt(v, 10)
	}
	return strings.Join(parts, ",")
}

func int64sSplit(text string) []int64 {
	var values []int64
	for _, part := range listSplit(text) {
		if v, err := strconv.ParseInt(part, 10, 64); err == nil {
			values = append(values, v)
		}
	}
	return values
}
