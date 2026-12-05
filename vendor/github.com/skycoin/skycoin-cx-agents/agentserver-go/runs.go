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
		entries, err := os.ReadDir(filepath.Join(s.dataDir, "runs"))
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
	if id := fmt.Sprintf("r-%s-%04x", stamp, suffix); id <= s.runIDLast {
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

// runFind returns the run of id, loading it from disk once.
func (s *server) runFind(id string) (*run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runFindLocked(id)
}

func (s *server) runFindLocked(id string) (*run, error) {
	if r := s.runs[id]; r != nil {
		return r, nil
	}
	if !runIDPattern.MatchString(id) {
		return nil, api.ErrorMake(api.CodeRunNotFound, "no run %q", id)
	}
	info, err := s.runRead(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil, api.ErrorMake(api.CodeRunNotFound, "no run %q", id)
	}
	if err != nil {
		return nil, err
	}
	r := &run{record: info, changed: make(chan struct{})}
	if stat, err := os.Stat(filepath.Join(s.runDir(id), "run.txt")); err == nil {
		r.updated = stat.ModTime()
	}
	s.runs[id] = r
	return r, nil
}

// runSave writes run.txt. The turns are in turn-N.txt, written as each
// turn starts and ends.
func (s *server) runSave(r *run) error {
	i := r.record
	record := settingsMake().
		set("id", i.ID).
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
	return settingsWrite(filepath.Join(s.runDir(i.ID), "run.txt"), record)
}

func totalsSet(record *settings, prefix string, t api.Totals) {
	record.setInt(prefix+"tokens_in", t.TokensIn).
		setInt(prefix+"tokens_out", t.TokensOut).
		setInt(prefix+"cache_read", t.CacheRead).
		setInt(prefix+"cache_write", t.CacheWrite).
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
		TokensIn:     record.getInt(prefix + "tokens_in"),
		TokensOut:    record.getInt(prefix + "tokens_out"),
		CacheRead:    record.getInt(prefix + "cache_read"),
		CacheWrite:   record.getInt(prefix + "cache_write"),
		CostUSD:      record.getFloat(prefix + "cost_usd"),
		CostSavedUSD: record.getFloat(prefix + "cost_saved_usd"),
		CostUnknown:  record.get(prefix+"cost_unknown") == "true",
		CacheHits:    int(record.getInt(prefix + "cache_hits")),
		CacheMisses:  int(record.getInt(prefix + "cache_misses")),
		Rounds:       int(record.getInt(prefix + "rounds")),
		ToolRuns:     int(record.getInt(prefix + "tool_runs")),
		ModelSeconds: record.getFloat(prefix + "model_seconds"),
		WallSeconds:  record.getFloat(prefix + "wall_seconds"),
	}
}

func totalsAdd(sum *api.Totals, t api.Totals) {
	sum.TokensIn += t.TokensIn
	sum.TokensOut += t.TokensOut
	sum.CacheRead += t.CacheRead
	sum.CacheWrite += t.CacheWrite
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

func (s *server) turnSave(id string, t api.Turn) error {
	record := settingsMake().
		setInt("n", int64(t.N)).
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
	dir := s.runDir(id)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("turn-%d.message.txt", t.N)), []byte(t.UserRequestText), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("turn-%d.answer.txt", t.N)), []byte(t.Answer), 0o600); err != nil {
		return err
	}
	return settingsWrite(filepath.Join(dir, fmt.Sprintf("turn-%d.txt", t.N)), record)
}

func (s *server) runRead(id string) (api.Run, error) {
	dir := s.runDir(id)
	record, err := settingsRead(filepath.Join(dir, "run.txt"))
	if err != nil {
		return api.Run{}, err
	}
	i := api.Run{
		ID:             record.get("id"),
		Sandbox:        record.get("sandbox"),
		Agent:          record.get("agent"),
		AgentTreeHash:  record.get("agent_tree_hash"),
		CXVersion:      record.get("cx_version"),
		Executor:       record.get("executor"),
		Mode:           record.get("mode"),
		Backend:        record.get("backend"),
		Model:          record.get("model"),
		CodeTools:      listSplit(record.get("code_tools")),
		Cache:          record.get("cache"),
		MaxCostUSD:     record.getFloat("max_cost_usd"),
		MaxReplyTokens: int(record.getInt("max_reply_tokens")),
		Reasoning:      record.get("reasoning"),
		WallSeconds:    int(record.getInt("wall_seconds")),
		PolicyHash:     record.get("policy_hash"),
		State:          record.get("state"),
		Reason:         record.get("reason"),
		Boundary:       record.get("boundary"),
		Created:        record.getTime("created"),
		Started:        record.getTime("started"),
		Ended:          record.getTime("ended"),
		ReplayOf:       record.get("replay_of"),
		Checks:         listSplit(record.get("checks")),
		HistoryPruned:  record.get("history_pruned"),
		Clock:          int64sSplit(record.get("clock")),
		Totals:         totalsGet(record, "total_"),
	}
	for n := 1; n <= int(record.getInt("turns")); n++ {
		t, err := s.turnRead(id, n)
		if err != nil {
			return api.Run{}, err
		}
		i.Turns = append(i.Turns, t)
	}
	if i.Turns == nil {
		i.Turns = []api.Turn{}
	}
	if i.Mode == api.ModeReplay {
		i.Replay = s.replayRead(id)
	}
	return i, nil
}

func (s *server) turnRead(id string, n int) (api.Turn, error) {
	dir := s.runDir(id)
	record, err := settingsRead(filepath.Join(dir, fmt.Sprintf("turn-%d.txt", n)))
	if err != nil {
		return api.Turn{}, err
	}
	userRequestBytes, _ := os.ReadFile(filepath.Join(dir, fmt.Sprintf("turn-%d.message.txt", n)))
	answer, _ := os.ReadFile(filepath.Join(dir, fmt.Sprintf("turn-%d.answer.txt", n)))
	return api.Turn{
		N:               n,
		UserRequestText: string(userRequestBytes),
		Answer:          string(answer),
		Start:           record.getTime("start"),
		End:             record.getTime("end"),
		ExitCode:        int(record.getInt("exit_code")),
		Interrupted:     record.get("interrupted") == "true",
		StartSnapshot:   record.get("start_snapshot"),
		EndSnapshot:     record.get("end_snapshot"),
		TapeHash:        record.get("tape_hash"),
		RecordHead:      record.get("record_head"),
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
	info := r.record
	info.Turns = append([]api.Turn{}, r.record.Turns...)
	info.CodeTools = append([]string{}, r.record.CodeTools...)
	info.Checks = append([]string{}, r.record.Checks...)
	if r.turn != nil && r.turn.n <= len(info.Turns) {
		info.Turns[r.turn.n-1].Totals = r.turn.totals
	}
	return info
}

func (s *server) runStart(w http.ResponseWriter, r *http.Request) error {
	var request api.RunStart
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	info, err := s.runStartCheck(request)
	if err != nil {
		return err
	}
	now := time.Now()
	if info.ID, err = s.runIDMake(now); err != nil {
		return err
	}
	info.Created = now
	info.State = api.RunStateStarting
	info.Turns = []api.Turn{}
	info.Checks = []string{}
	if err := os.MkdirAll(s.runDir(info.ID), 0o700); err != nil {
		return err
	}
	s.mu.Lock()
	if err := s.runSlotTakeLocked(info.Sandbox, info.ID); err != nil {
		s.mu.Unlock()
		os.RemoveAll(s.runDir(info.ID))
		return err
	}
	live := &run{record: info, changed: make(chan struct{}), updated: now}
	s.runs[info.ID] = live
	if err := s.runSave(live); err != nil {
		s.runSlotFreeLocked(info.Sandbox)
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
	info := api.Run{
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
		PolicyHash:     sandboxSettings.get("policy_hash"),
	}
	if info.Mode == "" {
		info.Mode = api.ModeRecord
	}
	if info.Mode != api.ModeRecord && info.Mode != api.ModeLive {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "mode %q is not record or live (replay is its own operation)", info.Mode)
	}
	if info.Executor == "" {
		info.Executor = api.ExecutorAuto
	}
	if info.Executor != api.ExecutorAuto && info.Executor != api.ExecutorOld && info.Executor != api.ExecutorVM {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "executor %q is not auto, old or vm (wasm only replays)", info.Executor)
	}
	if info.Cache == "" {
		info.Cache = api.CacheUse
	}
	if info.Cache != api.CacheUse && info.Cache != api.CacheRefresh && info.Cache != api.CacheOff {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "cache %q is not use, refresh or off", info.Cache)
	}
	if info.WallSeconds == 0 {
		info.WallSeconds = api.WallSecondsMost
	}
	if info.WallSeconds < 0 || info.WallSeconds > 24*3600 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "wall_seconds %d is out of range", info.WallSeconds)
	}
	if info.MaxReplyTokens < 0 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "max_reply_tokens is negative")
	}
	switch info.Reasoning {
	case "", "off", "low", "default":
	default:
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "reasoning %q is not off, low or default", info.Reasoning)
	}
	if info.CodeTools == nil {
		info.CodeTools = []string{}
	}
	for _, toolName := range info.CodeTools {
		if toolName == "check" {
			return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "the check tool needs the task checks of codingbench, the server runs run_cx only")
		}
		if !containsString(agent.CodeTools, toolName) {
			return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "agent %s has no code tool %q", agent.AgentName, toolName)
		}
	}
	backend, err := s.backendFind(info.Backend)
	if err != nil {
		return api.Run{}, err
	}
	info.Backend = backend.BackendName
	if info.Model == "" {
		info.Model = backend.Model
	}
	if request.MaxCostUSD != nil {
		info.MaxCostUSD = *request.MaxCostUSD
	}
	if info.MaxCostUSD < 0 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "max_cost_usd is negative")
	}
	if !backend.PricesKnown && info.MaxCostUSD > 0 {
		return api.Run{}, api.ErrorMake(api.CodeRequestInvalid, "backend %s has no known price, so a cost limit cannot hold; give max_cost_usd 0 to run with no limit", backend.BackendName)
	}
	if err := s.policyCheck(request.Sandbox, info); err != nil {
		return api.Run{}, err
	}
	return info, nil
}

func containsString(list []string, candidateText string) bool {
	for _, item := range list {
		if item == candidateText {
			return true
		}
	}
	return false
}

// runSlotTakeLocked marks the sandbox busy with the run, within the run
// limit.
func (s *server) runSlotTakeLocked(sandbox, id string) error {
	if active := s.sandboxRuns[sandbox]; active != "" {
		return api.ErrorMake(api.CodeSandboxBusy, "sandbox %q has the active run %s", sandbox, active)
	}
	if len(s.sandboxRuns) >= s.options.maxRuns {
		return api.ErrorMake(api.CodeRunLimit, "%d runs are active, the most -max-runs allows", len(s.sandboxRuns))
	}
	s.sandboxRuns[sandbox] = id
	return nil
}

func (s *server) runSlotFreeLocked(sandbox string) {
	delete(s.sandboxRuns, sandbox)
}

func (s *server) runList(w http.ResponseWriter, r *http.Request) error {
	query := r.URL.Query()
	limit, _ := strconv.Atoi(query.Get("limit"))
	entries, err := os.ReadDir(filepath.Join(s.dataDir, "runs"))
	if err != nil {
		return err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && runIDPattern.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	sort.Strings(ids)
	answers := []api.RunSummary{}
	for _, id := range ids {
		if after := query.Get("after"); after != "" && id <= after {
			continue
		}
		found, err := s.runFind(id)
		if err != nil {
			continue
		}
		s.mu.Lock()
		i := found.record
		summary := api.RunSummary{ID: i.ID, Sandbox: i.Sandbox, Agent: i.Agent, Mode: i.Mode, State: i.State, Turns: len(i.Turns),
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
	id := r.PathValue("run")
	s.mu.Lock()
	found, err := s.runFindLocked(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if api.RunActive(found.record.State) {
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, stop it first", id, found.record.State)
	}
	delete(s.runs, id)
	s.mu.Unlock()
	if err := os.RemoveAll(s.runDir(id)); err != nil {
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
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, resume it first and then send the message (Resume in the GUI, or agent-server-cli run resume %s)", found.record.ID, found.record.State, found.record.ID)
	case api.RunStateRunning:
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is running, send the message when its turn has ended", found.record.ID)
	default:
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, a message needs it idle", found.record.ID, found.record.State)
	}
	if found.record.Mode == api.ModeReplay {
		s.mu.Unlock()
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is a replay", found.record.ID)
	}
	if err := s.runSlotTakeLocked(found.record.Sandbox, found.record.ID); err != nil {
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
func (s *server) policyCheck(sandbox string, info api.Run) error {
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
