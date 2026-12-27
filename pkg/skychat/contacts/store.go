// Package contacts pkg/skychat/contacts/store.go c3-app-chat
//
// Package contacts stores this operator's private nicknames for public keys, on disk so Go
// and mobile UIs see them. They outrank peer-published names and are never sent out.
package contacts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/profile"
)

// pkPattern is the only key shape accepted, so the file cannot fill with strings that
// never match a real peer.
var pkPattern = regexp.MustCompile(`^[0-9a-f]{66}$`)

// MaxEntries bounds the address book, because the whole file is rewritten on every change.
const MaxEntries = 5000

// ErrFull is returned when a new name would exceed [MaxEntries]. Renaming an
// existing contact always succeeds.
var ErrFull = errors.New("skychat contacts: address book is full")

// Store is the on-disk address book from public key to name, safe for concurrent use.
type Store struct {
	mu    sync.RWMutex
	path  string
	names map[string]string
}

// OpenStore opens or prepares the book at path. A missing file is an empty book, but an
// unparsable one is an error, so nicknames are not silently discarded.
func OpenStore(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("skychat contacts: OpenStore: path required")
	}
	s := &Store{path: path, names: make(map[string]string)}

	raw, err := os.ReadFile(path) //nolint:gosec // operator-configured app path
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("skychat contacts: read %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return s, nil
	}
	var onDisk map[string]string
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		return nil, fmt.Errorf("skychat contacts: parse %s: %w", path, err)
	}
	for pk, name := range onDisk {
		if key, clean, ok := normalize(pk, name); ok {
			s.names[key] = clean
		}
	}
	return s, nil
}

// Name returns the operator's name for pk, or "" when there is none.
func (s *Store) Name(pk string) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.names[cipher.HexForm(strings.ToLower(strings.TrimSpace(pk)))]
}

// All returns a copy of the whole book.
func (s *Store) All() map[string]string {
	out := make(map[string]string)
	if s == nil {
		return out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	maps.Copy(out, s.names)
	return out
}

// Set names pk, or forgets it when name is empty. Returns the stored form.
func (s *Store) Set(pk, name string) (string, error) {
	if s == nil {
		return "", errors.New("skychat contacts: no store")
	}
	key := strings.ToLower(strings.TrimSpace(pk))
	key = cipher.HexForm(key)
	if !pkPattern.MatchString(key) {
		return "", fmt.Errorf("skychat contacts: %q is not a public key", pk)
	}
	clean := profile.NormalizeName(name)

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case clean == "":
		delete(s.names, key)
	default:
		if _, exists := s.names[key]; !exists && len(s.names) >= MaxEntries {
			return "", ErrFull
		}
		s.names[key] = clean
	}
	return clean, s.flushLocked()
}

// Merge adds names not already set and returns how many. It never overwrites, so an import
// cannot revert a rename, and it skips malformed entries.
func (s *Store) Merge(names map[string]string) (int, error) {
	if s == nil {
		return 0, errors.New("skychat contacts: no store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	added := 0
	for pk, name := range names {
		key, clean, ok := normalize(pk, name)
		if !ok {
			continue
		}
		if _, exists := s.names[key]; exists {
			continue
		}
		if len(s.names) >= MaxEntries {
			break
		}
		s.names[key] = clean
		added++
	}
	if added == 0 {
		return 0, nil
	}
	return added, s.flushLocked()
}

// Path is where the book lives, for logs and diagnostics.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// flushLocked writes the whole book by temp file and rename, so a crash cannot leave a
// truncated file. The caller holds the write lock.
func (s *Store) flushLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("skychat contacts: create dir: %w", err)
	}
	blob, err := json.MarshalIndent(s.names, "", "  ")
	if err != nil {
		return fmt.Errorf("skychat contacts: encode: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o600); err != nil {
		return fmt.Errorf("skychat contacts: write: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp) //nolint:errcheck // best-effort cleanup
		return fmt.Errorf("skychat contacts: replace: %w", err)
	}
	return nil
}

// normalize validates a key and cleans a name, reporting whether the pair is
// storable at all.
func normalize(pk, name string) (key, clean string, ok bool) {
	key = strings.ToLower(strings.TrimSpace(pk))
	key = cipher.HexForm(key)
	if !pkPattern.MatchString(key) {
		return "", "", false
	}
	clean = profile.NormalizeName(name)
	return key, clean, clean != ""
}
