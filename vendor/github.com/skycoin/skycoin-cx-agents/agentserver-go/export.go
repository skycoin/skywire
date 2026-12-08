package agentserver

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	agenttrace "github.com/skycoin/skycoin-cx-agents/agenttrace-go"
	modelbackend "github.com/skycoin/skycoin-cx-agents/modelbackend-go"
)

// Export and import (design 8.3). An export is a tar: manifest.txt with
// the run's identity and the SHA-256 of every other member, the run's
// files, the snapshots and objects they name, and the cache entries of the
// run's requests. It holds no key and no URL credentials.

const exportFormat = "agent-server export 1"

// exportMembers collects the members of a run's export, by archive path.
func (s *server) exportMembers(runRecord api.Run) (map[string][]byte, error) {
	members := map[string][]byte{}
	dir := s.runDir(runRecord.Identifier)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".new") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		members["run/"+e.Name()] = content
	}
	objects := map[string]bool{}
	for _, t := range runRecord.Turns {
		for _, snapshot := range []string{t.StartSnapshot, t.EndSnapshot} {
			if snapshot == "" {
				continue
			}
			content, err := os.ReadFile(s.snapshotPath(snapshot))
			if err != nil {
				return nil, err
			}
			members["snapshots/"+snapshot+".txt"] = content
			tree, err := snapshotParse(content)
			if err != nil {
				return nil, err
			}
			for _, e := range tree {
				objects[e.hash] = true
			}
		}
	}
	ops, err := s.fileOpsRead(runRecord.Identifier)
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		objects[op.before] = true
		objects[op.after] = true
	}
	for hash := range objects {
		if len(hash) != 64 {
			continue
		}
		content, err := s.objectRead(hash)
		if err != nil {
			return nil, err
		}
		members["objects/"+hash] = content
	}
	if policy, err := os.ReadFile(filepath.Join(s.sandboxDir(runRecord.Sandbox), "policy.cxpolicy")); err == nil {
		members["policy.cxpolicy"] = policy
	}
	cache, err := s.exportCache(runRecord)
	if err != nil {
		return nil, err
	}
	members["cache.txt"] = cache
	return members, nil
}

// exportCache writes the cache entries of the run's requests, one per
// line: key, status, backend, model, cost, request and reply, the last two
// escaped as tape fields are.
func (s *server) exportCache(runRecord api.Run) ([]byte, error) {
	var out bytes.Buffer
	backend := s.backends[runRecord.Backend]
	if backend == nil {
		return nil, nil
	}
	cache, err := s.cacheFor(runRecord.Sandbox)
	if err != nil {
		return nil, nil
	}
	events, err := s.eventsRead(runRecord.Identifier, eventsFilter{kinds: map[string]bool{agenttrace.KindLLM: true}})
	if err != nil {
		return nil, err
	}
	maxTokens, reasoning, err := forwardLimits(backend, runRecord)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, e := range events {
		model := runRecord.Model
		if model == "" {
			model = modelbackend.RequestModel([]byte(e.Request))
		}
		key := cacheKey(backend, model, maxTokens, reasoning, []byte(e.Request))
		if seen[key] {
			continue
		}
		seen[key] = true
		entry, found, err := cache.lookup(key)
		if err != nil || !found {
			continue
		}
		fmt.Fprintf(&out, "%s\t%d\t%s\t%s\t%s\t%s\t%s\n", key, entry.status, entry.backend, entry.model, strconv.FormatFloat(entry.costUSD, 'f', -1, 64),
			agenttrace.TapeEscape(string(entry.request)), agenttrace.TapeEscape(string(entry.reply)))
	}
	return out.Bytes(), nil
}

func (s *server) runExport(w http.ResponseWriter, r *http.Request) error {
	found, err := s.runFind(r.PathValue("run"))
	if err != nil {
		return err
	}
	s.mu.Lock()
	runRecord := runCopy(found)
	s.mu.Unlock()
	if api.RunActive(runRecord.State) {
		return api.ErrorMake(api.CodeRunStateInvalid, "run %s is %s, export it when it is done", runRecord.Identifier, runRecord.State)
	}
	members, err := s.exportMembers(runRecord)
	if err != nil {
		return err
	}
	backend := s.backends[runRecord.Backend]
	provider := runRecord.Backend
	if backend != nil {
		provider = backend.listing.Provider
	}
	manifest := settingsMake().
		set("format", exportFormat).
		set("run", runRecord.Identifier).
		set("agent", runRecord.Agent).
		set("agent_tree_hash", runRecord.AgentTreeHash).
		set("cx_version", runRecord.CXVersion).
		set("executor", runRecord.Executor).
		set("profile", s.sandboxProfile(runRecord.Sandbox)).
		set("policy_hash", runRecord.PolicyHash).
		set("provider", provider).
		set("model", runRecord.Model).
		setTime("exported", time.Now())
	names := make([]string, 0, len(members))
	for memberName := range members {
		names = append(names, memberName)
	}
	sort.Strings(names)
	for _, memberName := range names {
		manifest.set("member:"+memberName, hashHex(members[memberName]))
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", runRecord.Identifier+".tar"))
	archive := tar.NewWriter(w)
	write := func(memberName string, content []byte) error {
		if err := archive.WriteHeader(&tar.Header{Name: memberName, Mode: 0o600, Size: int64(len(content)), ModTime: time.Unix(0, 0), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := archive.Write(content)
		return err
	}
	if err := write("manifest.txt", manifest.bytes()); err != nil {
		return nil
	}
	for _, memberName := range names {
		if err := write(memberName, members[memberName]); err != nil {
			return nil
		}
	}
	return archive.Close()
}

func (s *server) sandboxProfile(sandboxName string) string {
	found, err := s.sandboxSettingsRead(sandboxName)
	if err != nil {
		return ""
	}
	return found.getText("profile")
}

// importBytesMost caps an imported archive.
const importBytesMost = 1 << 30

func (s *server) runImport(w http.ResponseWriter, r *http.Request) error {
	content, err := io.ReadAll(io.LimitReader(r.Body, importBytesMost+1))
	if err != nil {
		return err
	}
	if len(content) > importBytesMost {
		return api.ErrorMake(api.CodeTooLarge, "archive is over %d bytes", importBytesMost)
	}
	invalid := func(format string, args ...any) error {
		return api.ErrorMake(api.CodeImportInvalid, format, args...)
	}
	members := map[string][]byte{}
	var manifestBytes []byte
	archive := tar.NewReader(bytes.NewReader(content))
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return invalid("archive: %v", err)
		}
		memberName := header.Name
		if header.Typeflag != tar.TypeReg || strings.ContainsAny(memberName, " \t\n") || memberName != path.Clean(memberName) || path.IsAbs(memberName) || strings.HasPrefix(memberName, "../") || strings.Contains(memberName, "\\") || memberName == ".." {
			return invalid("member %q is not a plain file inside the archive", memberName)
		}
		body, err := io.ReadAll(archive)
		if err != nil {
			return invalid("member %s: %v", memberName, err)
		}
		if _, twice := members[memberName]; twice || (memberName == "manifest.txt" && manifestBytes != nil) {
			return invalid("member %s is in the archive twice", memberName)
		}
		if memberName == "manifest.txt" {
			manifestBytes = body
			continue
		}
		members[memberName] = body
	}
	if manifestBytes == nil {
		return invalid("the archive has no manifest.txt")
	}
	manifest, err := settingsParse(manifestBytes)
	if err != nil || manifest.getText("format") != exportFormat {
		return invalid("manifest.txt is not %q", exportFormat)
	}
	listed := 0
	for _, key := range manifest.keys {
		memberName, memberPrefixFound := strings.CutPrefix(key, "member:")
		if !memberPrefixFound {
			continue
		}
		listed++
		body, found := members[memberName]
		if !found {
			return invalid("member %s of the manifest is missing", memberName)
		}
		if hashHex(body) != manifest.getText(key) {
			return invalid("member %s does not match its hash in the manifest", memberName)
		}
	}
	if listed != len(members) {
		for memberName := range members {
			if manifest.getText("member:"+memberName) == "" {
				return invalid("member %s is not in the manifest", memberName)
			}
		}
	}
	for memberName, body := range members {
		switch {
		case strings.HasPrefix(memberName, "objects/"):
			if hash := strings.TrimPrefix(memberName, "objects/"); hashHex(body) != hash {
				return invalid("object %s does not match its name", hash)
			}
		case strings.HasPrefix(memberName, "snapshots/"):
			if hashHex(body)+".txt" != strings.TrimPrefix(memberName, "snapshots/") {
				return invalid("snapshot %s does not match its name", memberName)
			}
		case strings.HasPrefix(memberName, "run/"):
			if strings.Contains(strings.TrimPrefix(memberName, "run/"), "/") {
				return invalid("member %s is below run/ twice", memberName)
			}
		case memberName == "cache.txt", memberName == "policy.cxpolicy":
		default:
			return invalid("member %s is not a part of an export", memberName)
		}
	}
	record, err := settingsParse(members["run/run.txt"])
	if err != nil || record.getText("id") == "" {
		return invalid("run/run.txt is missing or not a run")
	}
	now := time.Now()
	runIdentifier, err := s.runIDMake(now)
	if err != nil {
		return err
	}
	dir := s.runDir(runIdentifier)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for memberName, body := range members {
		var target string
		switch {
		case strings.HasPrefix(memberName, "objects/"):
			if _, err := s.objectWrite(body); err != nil {
				return err
			}
			continue
		case strings.HasPrefix(memberName, "snapshots/"):
			target = filepath.Join(s.stateFolder, "snapshots", strings.TrimPrefix(memberName, "snapshots/"))
		case strings.HasPrefix(memberName, "run/"):
			target = filepath.Join(dir, strings.TrimPrefix(memberName, "run/"))
		default:
			continue
		}
		if err := os.WriteFile(target, body, 0o600); err != nil {
			return err
		}
	}
	if err := s.importCache(members["cache.txt"]); err != nil {
		return err
	}
	runRecord, err := s.runRead(runIdentifier)
	if err != nil {
		return err
	}
	runRecord.ReplayOf = runRecord.Identifier
	runRecord.Identifier = runIdentifier
	runRecord.State = api.RunStateImported
	runRecord.Reason = ""
	runRecord.Checks = []string{}
	imported := &run{record: runRecord, changed: make(chan struct{}), updated: now}
	s.mu.Lock()
	s.runs[runIdentifier] = imported
	err = s.runSave(imported)
	answer := runCopy(imported)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return jsonWrite(w, http.StatusCreated, answer)
}

// importCache stores the cache entries of an import in the shared cache.
func (s *server) importCache(text []byte) error {
	if len(text) == 0 {
		return nil
	}
	cache, err := s.sharedCache()
	if err != nil {
		return err
	}
	return cache.db.Update(func(tx *bolt.Tx) error {
		for _, line := range strings.Split(string(text), "\n") {
			fields := strings.Split(line, "\t")
			if len(fields) != 7 || len(fields[0]) != 64 {
				continue
			}
			status, _ := strconv.Atoi(fields[1])
			cost, _ := strconv.ParseFloat(fields[4], 64)
			entry := cacheEntry{backend: fields[2], model: fields[3], created: time.Now(), status: status, costUSD: cost,
				request: []byte(agenttrace.TapeUnescape(fields[5])), reply: []byte(agenttrace.TapeUnescape(fields[6]))}
			if err := tx.Bucket(cacheEntriesBucket).Put([]byte(fields[0]), entry.encode()); err != nil {
				return err
			}
		}
		return nil
	})
}
