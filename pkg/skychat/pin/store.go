// Package pin pkg/skychat/pin/store.go c3-app-chat
//
// Package pin keeps the conversations pinned to the top of the chat list, in
// the order they show, each named by its thread key (a peer's public key hex
// or a group ID). Local, never sent to a peer.
package pin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// MaxEntries bounds the pinned list.
const MaxEntries = 100

// maxKeyLen bounds a thread key. Keys are 66 hex characters or a group ID.
const maxKeyLen = 128

// ErrFull is returned when the pinned list would grow past MaxEntries.
var ErrFull = errors.New("skychat pin: list is full")

// ErrBadKey is returned for an empty or oversized thread key.
var ErrBadKey = errors.New("skychat pin: bad thread key")

type onDisk struct {
	Pinned []string `json:"pinned"`
}

// Store is the on-disk pinned list. Safe for concurrent use.
type Store struct {
	mu     sync.RWMutex
	path   string
	pinned []string
}

// OpenStore opens the store at path. A missing file pins nothing.
func OpenStore(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("skychat pin: OpenStore: path required")
	}
	s := &Store{path: path}
	raw, err := os.ReadFile(path) //nolint:gosec // operator-configured app path
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("skychat pin: read %s: %w", path, err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return s, nil
	}
	var d onDisk
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("skychat pin: parse %s: %w", path, err)
	}
	for _, k := range d.Pinned {
		if validKey(k) && !slices.Contains(s.pinned, k) && len(s.pinned) < MaxEntries {
			s.pinned = append(s.pinned, k)
		}
	}
	return s, nil
}

func validKey(k string) bool { return k != "" && len(k) <= maxKeyLen && strings.TrimSpace(k) == k }

// List is the pinned keys, the top of the chat list first.
func (s *Store) List() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.pinned)
}

// Pinned is whether the conversation key is pinned.
func (s *Store) Pinned(key string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Contains(s.pinned, key)
}

// SetPinned pins the conversation key at the top of the list, or unpins it.
// Pinning a pinned key leaves its place.
func (s *Store) SetPinned(key string, pinned bool) error {
	if !validKey(key) {
		return ErrBadKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.pinned, key)
	switch {
	case pinned && i >= 0, !pinned && i < 0:
		return nil
	case pinned:
		if len(s.pinned) >= MaxEntries {
			return ErrFull
		}
		s.pinned = append([]string{key}, s.pinned...)
	default:
		s.pinned = slices.Delete(s.pinned, i, i+1)
	}
	return s.flushLocked()
}

// flushLocked writes the store through a temp file and a rename, so a crash
// mid-write cannot leave a file OpenStore refuses. Caller holds the lock.
func (s *Store) flushLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("skychat pin: create dir: %w", err)
	}
	blob, err := json.MarshalIndent(onDisk{Pinned: s.pinned}, "", "  ")
	if err != nil {
		return fmt.Errorf("skychat pin: encode: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o600); err != nil {
		return fmt.Errorf("skychat pin: write: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp) //nolint:errcheck // best-effort cleanup
		return fmt.Errorf("skychat pin: replace: %w", err)
	}
	return nil
}
