package agentserver

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

var sandboxNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func (s *server) sandboxDir(sandboxName string) string {
	return filepath.Join(s.stateFolder, "sandboxes", sandboxName)
}

// sandboxFolder is the cwd of cx for the sandbox.
func (s *server) sandboxFolder(sandboxName string) string {
	return filepath.Join(s.sandboxDir(sandboxName), "folder")
}

// sandboxSpiffs is the folder of the agent's files, /spiffs to the agent.
func (s *server) sandboxSpiffs(sandboxName string) string {
	return filepath.Join(s.sandboxFolder(sandboxName), "spiffs")
}

func (s *server) sandboxSettingsRead(sandboxName string) (*settings, error) {
	if !sandboxNamePattern.MatchString(sandboxName) {
		return nil, api.ErrorMake(api.CodeSandboxNotFound, "no sandbox %q", sandboxName)
	}
	found, err := settingsRead(filepath.Join(s.sandboxDir(sandboxName), "sandbox.txt"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, api.ErrorMake(api.CodeSandboxNotFound, "no sandbox %q", sandboxName)
	}
	return found, err
}

// pathClean turns an API path below spiffs/ into a clean relative path, as
// sandbox.PathClean does: no absolute path after the leading slash is
// dropped, no "..", no backslash or NUL. "" and "/" are the spiffs root ".".
func pathClean(p string) (string, error) {
	p = strings.TrimPrefix(p, "/")
	if rest, found := strings.CutPrefix(p, "spiffs/"); found {
		p = rest
	} else if p == "spiffs" {
		p = ""
	}
	if strings.ContainsAny(p, "\\\x00") {
		return "", api.ErrorMake(api.CodePathInvalid, "path %q has a backslash or NUL", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", api.ErrorMake(api.CodePathInvalid, "path %q leaves the sandbox", p)
		}
	}
	if p == "" {
		return ".", nil
	}
	return path.Clean(p), nil
}

// treeEntry is one file of a tree: its path below spiffs/, size and hash.
type treeEntry struct {
	path  string
	bytes int64
	hash  string
}

// treeRead walks a folder and hashes each regular file, sorted by path.
func treeRead(root string) ([]treeEntry, error) {
	var entries []treeEntry
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && file == root {
				return filepath.SkipDir
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		entries = append(entries, treeEntry{path: filepath.ToSlash(rel), bytes: int64(len(content)), hash: hashHex(content)})
		return nil
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	return entries, err
}

// treeText is the snapshot text of a tree, one "path TAB size TAB sha256"
// line per file. Its SHA-256 is the tree hash.
func treeText(entries []treeEntry) []byte {
	var out strings.Builder
	for _, e := range entries {
		out.WriteString(e.path)
		out.WriteByte('\t')
		out.WriteString(itoa(e.bytes))
		out.WriteByte('\t')
		out.WriteString(e.hash)
		out.WriteByte('\n')
	}
	return []byte(out.String())
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}

func (s *server) sandboxAnswer(sandboxName string, detail bool) (api.Sandbox, error) {
	found, err := s.sandboxSettingsRead(sandboxName)
	if err != nil {
		return api.Sandbox{}, err
	}
	answer := api.Sandbox{
		SandboxName:  sandboxName,
		Backing:      found.getText("backing"),
		Profile:      found.getText("profile"),
		PolicyHash:   found.getText("policy_hash"),
		History:      found.getText("history"),
		HistoryBytes: found.getInt("history_bytes"),
		CacheScope:   found.getText("cache_scope"),
		State:        api.SandboxStateIdle,
		Runs:         s.sandboxRunIDs(sandboxName),
		Created:      found.getTime("created"),
	}
	s.mu.Lock()
	if run := s.sandboxRuns[sandboxName]; run != "" {
		answer.State = api.SandboxStateBusy
		answer.ActiveRun = run
	}
	s.mu.Unlock()
	entries, err := treeRead(s.sandboxSpiffs(sandboxName))
	if err != nil {
		return api.Sandbox{}, err
	}
	answer.Files = len(entries)
	for _, e := range entries {
		answer.Bytes += e.bytes
	}
	answer.HistoryBytesUsed = s.historyBytesUsed(sandboxName)
	if detail {
		answer.Folder = s.sandboxFolder(sandboxName)
		answer.TreeHash = hashHex(treeText(entries))
		if policy, err := os.ReadFile(filepath.Join(s.sandboxDir(sandboxName), "policy.cxpolicy")); err == nil {
			answer.Policy = string(policy)
		}
	}
	return answer, nil
}

func (s *server) sandboxCreate(w http.ResponseWriter, r *http.Request) error {
	var request api.SandboxCreate
	if err := jsonRead(r, &request); err != nil {
		return err
	}
	if err := s.sandboxMake(request); err != nil {
		return err
	}
	answer, err := s.sandboxAnswer(request.SandboxName, true)
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusCreated, answer)
}

// sandboxDefaultEnsure makes the sandbox named api.SandboxNameDefault when
// the server has none, so a new user can start a chat at once.
func (s *server) sandboxDefaultEnsure() error {
	names, err := s.sandboxNames()
	if err != nil || len(names) > 0 {
		return err
	}
	return s.sandboxMake(api.SandboxCreate{SandboxName: api.SandboxNameDefault})
}

// sandboxMake checks a sandbox create request, fills its defaults and makes
// the sandbox folder and its settings.
func (s *server) sandboxMake(request api.SandboxCreate) error {
	if !sandboxNamePattern.MatchString(request.SandboxName) {
		return api.ErrorMake(api.CodeRequestInvalid, "sandbox name %q is not [a-z0-9-], 1 to 64 long, starting with a letter or digit", request.SandboxName)
	}
	if request.Backing == "" {
		request.Backing = api.BackingOS
	}
	if request.Profile == "" {
		request.Profile = api.ProfileTest
	}
	if request.History == "" {
		request.History = api.HistoryOperations
	}
	if request.HistoryBytes == 0 {
		request.HistoryBytes = api.HistoryBytesDefault
	}
	switch request.Backing {
	case api.BackingOS:
	case api.BackingMemory:
		return api.ErrorMake(api.CodeBackingUnsupported, "backing memory needs cx to load and save its ram disk, not built yet (T58l)")
	default:
		return api.ErrorMake(api.CodeRequestInvalid, "backing %q is not os or memory", request.Backing)
	}
	if request.Profile != api.ProfileTest && request.Profile != api.ProfileDesktop {
		return api.ErrorMake(api.CodeRequestInvalid, "profile %q is not test or desktop", request.Profile)
	}
	if request.History != api.HistoryOff && request.History != api.HistorySnapshots && request.History != api.HistoryOperations {
		return api.ErrorMake(api.CodeRequestInvalid, "history %q is not off, snapshots or operations", request.History)
	}
	if request.CacheScope == "" {
		request.CacheScope = "shared"
	}
	if request.CacheScope != "shared" && request.CacheScope != "private" {
		return api.ErrorMake(api.CodeRequestInvalid, "cache_scope %q is not shared or private", request.CacheScope)
	}
	if request.HistoryBytes < 0 {
		return api.ErrorMake(api.CodeRequestInvalid, "history_bytes is negative")
	}
	if request.From != "" && request.FromRun != "" {
		return api.ErrorMake(api.CodeRequestInvalid, "give from or from_run, not both")
	}
	if request.Policy != "" {
		if err := s.cxPolicyCheck(request.SandboxName, request.Policy); err != nil {
			return err
		}
	}
	if request.From != "" {
		if _, err := s.sandboxSettingsRead(request.From); err != nil {
			return err
		}
	}
	dir := s.sandboxDir(request.SandboxName)
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return api.ErrorMake(api.CodeSandboxExists, "sandbox %q exists", request.SandboxName)
		}
		return err
	}
	created := false
	defer func() {
		if !created {
			os.RemoveAll(dir)
		}
	}()
	for _, sub := range []string{"folder/spiffs"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return err
		}
	}
	policyHash := ""
	if request.Policy != "" {
		if err := os.WriteFile(filepath.Join(dir, "policy.cxpolicy"), []byte(request.Policy), 0o600); err != nil {
			return err
		}
		policyHash = hashHex([]byte(request.Policy))
	}
	if request.From != "" {
		if err := folderCopy(s.sandboxSpiffs(request.From), s.sandboxSpiffs(request.SandboxName)); err != nil {
			return err
		}
	}
	if request.FromRun != "" {
		if err := s.sandboxFillFromRun(request.SandboxName, request.FromRun, request.Turn); err != nil {
			return err
		}
	}
	sandboxSettings := settingsMake().
		set("backing", request.Backing).
		set("profile", request.Profile).
		set("policy_hash", policyHash).
		set("history", request.History).
		setInt("history_bytes", request.HistoryBytes).
		set("cache_scope", request.CacheScope).
		setTime("created", time.Now())
	if err := settingsWrite(filepath.Join(dir, "sandbox.txt"), sandboxSettings); err != nil {
		return err
	}
	created = true
	return nil
}

// folderCopy copies the regular files below from into to.
func folderCopy(from, to string) error {
	return filepath.WalkDir(from, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, file)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o600)
	})
}

func (s *server) sandboxNames() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.stateFolder, "sandboxes"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && sandboxNamePattern.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func (s *server) sandboxList(w http.ResponseWriter, r *http.Request) error {
	names, err := s.sandboxNames()
	if err != nil {
		return err
	}
	answers := []api.Sandbox{}
	for _, sandboxName := range names {
		answer, err := s.sandboxAnswer(sandboxName, false)
		if err != nil {
			continue
		}
		answers = append(answers, answer)
	}
	return jsonWrite(w, http.StatusOK, answers)
}

func (s *server) sandboxShow(w http.ResponseWriter, r *http.Request) error {
	answer, err := s.sandboxAnswer(r.PathValue("name"), true)
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, answer)
}

// sandboxBusyCheck refuses a change to a sandbox with an active run.
func (s *server) sandboxBusyCheck(sandboxName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.sandboxRuns[sandboxName]; run != "" {
		return api.ErrorMake(api.CodeSandboxBusy, "sandbox %q has the active run %s", sandboxName, run)
	}
	return nil
}

func (s *server) sandboxDelete(w http.ResponseWriter, r *http.Request) error {
	sandboxName := r.PathValue("name")
	if _, err := s.sandboxSettingsRead(sandboxName); err != nil {
		return err
	}
	if err := s.sandboxBusyCheck(sandboxName); err != nil {
		return err
	}
	deleted := 0
	if r.URL.Query().Get("force") == "1" {
		for _, run := range s.sandboxRunIDs(sandboxName) {
			if err := os.RemoveAll(s.runDir(run)); err != nil {
				return err
			}
			deleted++
		}
	}
	if err := os.RemoveAll(s.sandboxDir(sandboxName)); err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, api.SandboxDeleted{Deleted: true, RunsDeleted: deleted})
}

// sandboxRoot opens the spiffs folder of a sandbox as an os.Root, which
// refuses any path that leaves it, symlinks included.
func (s *server) sandboxRoot(sandboxName string) (*os.Root, error) {
	if _, err := s.sandboxSettingsRead(sandboxName); err != nil {
		return nil, err
	}
	return os.OpenRoot(s.sandboxSpiffs(sandboxName))
}

func (s *server) fileList(w http.ResponseWriter, r *http.Request) error {
	sandboxName := r.PathValue("name")
	clean, err := pathClean(r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	root, err := s.sandboxRoot(sandboxName)
	if err != nil {
		return err
	}
	defer root.Close()
	entries := []api.FileEntry{}
	err = fs.WalkDir(root.FS(), clean, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return api.ErrorMake(api.CodeFileNotFound, "no %q in sandbox %q", clean, sandboxName)
			}
			return err
		}
		if file == "." {
			return nil
		}
		if d.IsDir() {
			entries = append(entries, api.FileEntry{Path: file, Kind: api.FileKindDirectory})
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		content, err := root.ReadFile(file)
		if err != nil {
			return err
		}
		entries = append(entries, api.FileEntry{Path: file, Kind: api.FileKindFile, Bytes: int64(len(content)), Hash: hashHex(content)})
		return nil
	})
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, entries)
}

func (s *server) fileRead(w http.ResponseWriter, r *http.Request) error {
	sandboxName := r.PathValue("name")
	clean, err := pathClean(r.PathValue("path"))
	if err != nil {
		return err
	}
	root, err := s.sandboxRoot(sandboxName)
	if err != nil {
		return err
	}
	defer root.Close()
	content, err := root.ReadFile(clean)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return api.ErrorMake(api.CodeFileNotFound, "no %q in sandbox %q", clean, sandboxName)
		}
		return api.ErrorMake(api.CodePathInvalid, "%v", err)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err = w.Write(content)
	return err
}

func (s *server) fileWrite(w http.ResponseWriter, r *http.Request) error {
	sandboxName := r.PathValue("name")
	clean, err := pathClean(r.PathValue("path"))
	if err != nil {
		return err
	}
	if clean == "." {
		return api.ErrorMake(api.CodePathInvalid, "a file write needs a file path")
	}
	root, err := s.sandboxRoot(sandboxName)
	if err != nil {
		return err
	}
	defer root.Close()
	content, err := io.ReadAll(io.LimitReader(r.Body, s.options.fileBytesMax+1))
	if err != nil {
		return err
	}
	if int64(len(content)) > s.options.fileBytesMax {
		return api.ErrorMake(api.CodeTooLarge, "file is over %d bytes", s.options.fileBytesMax)
	}
	err = s.sandboxUserChange(sandboxName, func() error {
		if dir := path.Dir(clean); dir != "." {
			if err := root.MkdirAll(dir, 0o700); err != nil {
				return api.ErrorMake(api.CodePathInvalid, "%v", err)
			}
		}
		if err := root.WriteFile(clean, content, 0o600); err != nil {
			return api.ErrorMake(api.CodePathInvalid, "%v", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, api.FileWritten{Path: clean, Bytes: int64(len(content)), Hash: hashHex(content)})
}

func (s *server) fileDelete(w http.ResponseWriter, r *http.Request) error {
	sandboxName := r.PathValue("name")
	clean, err := pathClean(r.PathValue("path"))
	if err != nil {
		return err
	}
	if clean == "." {
		return api.ErrorMake(api.CodePathInvalid, "a file delete needs a path")
	}
	root, err := s.sandboxRoot(sandboxName)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(clean); err != nil {
		return api.ErrorMake(api.CodeFileNotFound, "no %q in sandbox %q", clean, sandboxName)
	}
	err = s.sandboxUserChange(sandboxName, func() error {
		return root.RemoveAll(clean)
	})
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusOK, api.Deleted{Deleted: true})
}

// sandboxRunIDs lists the runs made in a sandbox, oldest first.
func (s *server) sandboxRunIDs(sandboxName string) []string {
	runs := []string{}
	entries, err := os.ReadDir(filepath.Join(s.stateFolder, "runs"))
	if err != nil {
		return runs
	}
	for _, e := range entries {
		found, err := settingsRead(filepath.Join(s.stateFolder, "runs", e.Name(), "run.txt"))
		if err == nil && found.getText("sandbox") == sandboxName {
			runs = append(runs, e.Name())
		}
	}
	return runs
}

func (s *server) runDir(run string) string {
	return filepath.Join(s.stateFolder, "runs", run)
}
