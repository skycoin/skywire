package agentserver

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The object store keeps each file version once, named by its SHA-256:
// DATA/objects/ab/cdef... A snapshot is a text file of the files below a
// sandbox's spiffs/, one "path TAB size TAB sha256" line each, sorted by
// path. Its SHA-256 is the tree hash and its id, so an unchanged tree is
// one snapshot and an unchanged file one line, never a second copy.

func (s *server) objectPath(hash string) string {
	return filepath.Join(s.stateFolder, "objects", hash[:2], hash[2:])
}

// objectWrite stores content under its hash, once.
func (s *server) objectWrite(content []byte) (string, error) {
	hash := hashHex(content)
	path := s.objectPath(hash)
	if _, err := os.Stat(path); err == nil {
		return hash, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return hash, fileWriteAtomic(path, content)
}

func (s *server) objectRead(hash string) ([]byte, error) {
	if len(hash) != 64 {
		return nil, fmt.Errorf("object %q is not a SHA-256", hash)
	}
	content, err := os.ReadFile(s.objectPath(hash))
	if err != nil {
		return nil, err
	}
	if hashHex(content) != hash {
		return nil, fmt.Errorf("object %s does not match its hash", hash)
	}
	return content, nil
}

// snapshotPath is the file of a snapshot. Snapshots are content addressed
// and shared, so a run's snapshots outlive a deleted sandbox.
func (s *server) snapshotPath(snapshotIdentifier string) string {
	return filepath.Join(s.stateFolder, "snapshots", snapshotIdentifier+".txt")
}

// fileStamp is the size and modification time of a file at its last
// snapshot, so an unchanged file is not read and hashed again.
type fileStamp struct {
	bytes    int64
	modified time.Time
	hash     string
}

// snapshotTake walks spiffs/ of a sandbox, stores every file version as an
// object and writes the snapshot. It returns the snapshot id.
func (s *server) snapshotTake(sandbox string) (string, error) {
	root := s.sandboxSpiffs(sandbox)
	s.stampsMu.Lock()
	stamps := s.stamps[sandbox]
	s.stampsMu.Unlock()
	recent := time.Now().Add(-2 * time.Second)
	next := map[string]fileStamp{}
	var entries []treeEntry
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		sandboxFileStat, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		stamp, known := stamps[rel]
		if !known || stamp.bytes != sandboxFileStat.Size() || !stamp.modified.Equal(sandboxFileStat.ModTime()) || sandboxFileStat.ModTime().After(recent) || !s.objectExists(stamp.hash) {
			content, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			hash, err := s.objectWrite(content)
			if err != nil {
				return err
			}
			stamp = fileStamp{bytes: int64(len(content)), modified: sandboxFileStat.ModTime(), hash: hash}
		}
		next[rel] = stamp
		entries = append(entries, treeEntry{path: rel, bytes: stamp.bytes, hash: stamp.hash})
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	text := treeText(entries)
	snapshotIdentifier := hashHex(text)
	path := s.snapshotPath(snapshotIdentifier)
	if _, err := os.Stat(path); err != nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", err
		}
		if err := fileWriteAtomic(path, text); err != nil {
			return "", err
		}
	}
	s.stampsMu.Lock()
	s.stamps[sandbox] = next
	s.stampsMu.Unlock()
	return snapshotIdentifier, nil
}

func (s *server) objectExists(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	_, err := os.Stat(s.objectPath(hash))
	return err == nil
}

// snapshotRead reads a snapshot.
func (s *server) snapshotRead(snapshotIdentifier string) ([]treeEntry, error) {
	content, err := os.ReadFile(s.snapshotPath(snapshotIdentifier))
	if err != nil {
		return nil, err
	}
	return snapshotParse(content)
}

func snapshotParse(content []byte) ([]treeEntry, error) {
	var entries []treeEntry
	scanner := bufio.NewScanner(bytes.NewReader(content))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "\t")
		if len(fields) != 3 {
			return nil, fmt.Errorf("snapshot line %q is not path, size and hash", scanner.Text())
		}
		fileSizeBytes, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return nil, err
		}
		entries = append(entries, treeEntry{path: fields[0], bytes: fileSizeBytes, hash: fields[2]})
	}
	return entries, scanner.Err()
}

// treeWrite makes the files below root equal entries: it writes the files
// that differ or are missing and removes the files not in entries. Folders
// stay, since the agents need theirs.
func (s *server) treeWrite(root string, entries []treeEntry) error {
	want := map[string]treeEntry{}
	for _, e := range entries {
		clean, err := pathClean(e.path)
		if err != nil || clean != e.path {
			return fmt.Errorf("snapshot path %q is not clean", e.path)
		}
		want[e.path] = e
	}
	current, err := treeRead(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := map[string]string{}
	for _, e := range current {
		have[e.path] = e.hash
		if _, keep := want[e.path]; !keep {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(e.path))); err != nil {
				return err
			}
		}
	}
	for _, e := range entries {
		if have[e.path] == e.hash {
			continue
		}
		content, err := s.objectRead(e.hash)
		if err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(e.path))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// snapshotRestore writes a snapshot back to the sandbox's spiffs/.
func (s *server) snapshotRestore(sandbox, snapshotIdentifier string) error {
	entries, err := s.snapshotRead(snapshotIdentifier)
	if err != nil {
		return err
	}
	if err := s.treeWrite(s.sandboxSpiffs(sandbox), entries); err != nil {
		return err
	}
	s.stampsMu.Lock()
	delete(s.stamps, sandbox)
	s.stampsMu.Unlock()
	return nil
}
