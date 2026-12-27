// Package profile pkg/skychat/profile/store.go c3-app-chat
//
// Where a visor keeps the profile it publishes, as one plain JSON file. It is not encrypted
// because any stranger may ask for it.
package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Store holds this visor's published profile on disk. It is safe for concurrent use.
type Store struct {
	mu   sync.RWMutex
	path string

	// cached is the last good profile, so strangers' requests do not touch the disk.
	cached Profile
}

// OpenStore opens the profile file at path. A missing file is an empty profile, but an
// unparsable one is an error rather than being silently discarded.
func OpenStore(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("skychat profile: OpenStore: path required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, fmt.Errorf("skychat profile: OpenStore: mkdir: %w", err)
	}
	s := &Store{path: path}
	b, err := os.ReadFile(path) //nolint:gosec // operator-controlled path from the visor config
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("skychat profile: OpenStore: read: %w", err)
	}
	if len(b) == 0 {
		return s, nil
	}
	var p Profile
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("skychat profile: OpenStore: parse %s: %w", path, err)
	}
	// The file can be edited by hand, so validate on load. A bad avatar is dropped and the name
	// is kept.
	if norm, err := Normalize(p); err == nil {
		s.cached = norm
	} else {
		s.cached = Profile{Name: NormalizeName(p.Name), Updated: p.Updated.UTC()}
	}
	return s, nil
}

// Load returns the current profile. Never fails: an unset profile is the
// zero value, which every caller renders as "nothing said".
func (s *Store) Load() (Profile, error) {
	if s == nil {
		return Profile{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cached, nil
}

// Save normalizes and persists p and returns what was stored. It writes by rename and
// updates the cache only afterwards, so memory and disk agree.
func (s *Store) Save(p Profile) (Profile, error) {
	if s == nil {
		return Profile{}, errors.New("skychat profile: Save: no store")
	}
	// Stamp here so an RPC caller cannot backdate Updated.
	p.Updated = time.Now().UTC()
	norm, err := Normalize(p)
	if err != nil {
		return Profile{}, err
	}
	b, err := json.MarshalIndent(&norm, "", "  ")
	if err != nil {
		return Profile{}, fmt.Errorf("skychat profile: Save: encode: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".profile-*.tmp")
	if err != nil {
		return Profile{}, fmt.Errorf("skychat profile: Save: temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) //nolint:errcheck // no-op once the rename has taken it

	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close() //nolint:errcheck
		return Profile{}, fmt.Errorf("skychat profile: Save: write: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close() //nolint:errcheck
		return Profile{}, fmt.Errorf("skychat profile: Save: sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Profile{}, fmt.Errorf("skychat profile: Save: close: %w", err)
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		return Profile{}, fmt.Errorf("skychat profile: Save: chmod: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return Profile{}, fmt.Errorf("skychat profile: Save: rename: %w", err)
	}
	s.cached = norm
	return norm, nil
}

// Clear removes the published profile and its file. It is idempotent.
func (s *Store) Clear() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cached = Profile{}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("skychat profile: Clear: %w", err)
	}
	return nil
}

// Path reports where this store writes, for diagnostics.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}
