// Package appcommon pkg/app/appcommon/log_store_memory.go c2-vis-appsvc
package appcommon

import (
	"io"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// maxMemLogs bounds the in-memory ring so a long-lived app cannot grow it without limit.
// The oldest entries are dropped first.
const maxMemLogs = 4096

type memLogEntry struct {
	t time.Time
	s string
}

type memLogStore struct {
	mx   sync.RWMutex
	logs []memLogEntry
}

func newMemLogStore() *memLogStore {
	return &memLogStore{logs: make([]memLogEntry, 0, 64)}
}

func (m *memLogStore) add(t time.Time, s string) {
	m.mx.Lock()
	defer m.mx.Unlock()
	m.logs = append(m.logs, memLogEntry{t: t, s: s})
	if over := len(m.logs) - maxMemLogs; over > 0 {
		m.logs = m.logs[over:]
	}
}

// Write implements io.Writer. The log line carries an RFC3339Nano timestamp in
// bytes [1 : 1+len(timeLayout)], matching the native store's framing.
func (m *memLogStore) Write(p []byte) (int, error) {
	if len(p) < len(timeLayout)+2 {
		return 0, io.ErrShortBuffer
	}
	t, err := time.Parse(timeLayout, string(p[1:1+len(timeLayout)]))
	if err != nil {
		t = time.Time{}
	}
	m.add(t, string(p))
	return len(p), nil
}

// Store implements LogStore.
func (m *memLogStore) Store(t time.Time, s string) error {
	m.add(t, s)
	return nil
}

// LogsSince implements LogStore.
func (m *memLogStore) LogsSince(t time.Time) ([]string, error) {
	m.mx.RLock()
	defer m.mx.RUnlock()
	out := make([]string, 0)
	for _, e := range m.logs {
		if !e.t.Before(t) {
			out = append(out, e.s)
		}
	}
	return out, nil
}

// Fire implements logging.Hook.
func (m *memLogStore) Fire(entry *logging.Entry) error {
	s, err := entry.String()
	if err != nil {
		return err
	}
	// Mirror the native store's timestamp parse from the rendered line so
	// LogsSince ordering is consistent, falling back to the entry time.
	t := entry.Time
	if len(s) >= len(timeLayout)+2 {
		if parsed, perr := time.Parse(timeLayout, strings.Split(s[1:1+len(timeLayout)], "]")[0]); perr == nil {
			t = parsed
		}
	}
	m.add(t, s)
	return nil
}

// Levels implements logging.Hook.
func (m *memLogStore) Levels() []logging.Level { return logging.AllLevels }

// Flush implements LogStore.
func (m *memLogStore) Flush() error { return nil }
