// Package logstore pkg/visor/logstore/logstore.go c3-vis-core
package logstore

import (
	"sync"

	"github.com/skycoin/skywire/pkg/logging"
)

// LogRealLineKey is a key in the log entry that denotes real log line number
// in the total log (not limited by capacity of runtime log store)
const LogRealLineKey = "log_line"

// Store is in-memory log store that returns all logs as a single string
type Store interface {
	// GetLogs returns stored logs and the number n of entries dropped for capacity, so the
	// oldest entry is the (n+1)th.
	GetLogs() ([]string, int64)
	// GetLogsSince returns entries after since (0 means all), the count missed because they aged
	// out, and the latest log_line to pass as since next time.
	GetLogsSince(since int64) (entries []string, dropped int64, latest int64)
}

// DefaultHookLevel is the store hook's most verbose level. Debug and trace would put a
// mutex and a second JSON encode on every hot log line.
const DefaultHookLevel = logging.InfoLevel

// MakeStore returns a store of up to max entries, overwriting the oldest, and the logrus
// hook to register, which accepts DefaultHookLevel and above.
func MakeStore(maxx int) (Store, logging.Hook) {
	return MakeStoreLevel(maxx, DefaultHookLevel)
}

// MakeStoreLevel is MakeStore with a minimum hook level. Less severe entries never pay the
// JSON encode or the mutex.
func MakeStoreLevel(maxx int, level logging.Level) (Store, logging.Hook) {
	if level > logging.TraceLevel {
		level = logging.TraceLevel
	}
	levels := make([]logging.Level, level+1)
	copy(levels, logging.AllLevels[:level+1])
	entries := make([]string, maxx)
	formatter := &logging.JSONFormatter{}
	store := &store{cap: int64(maxx), entries: entries, formatter: formatter, levels: levels}
	return store, store
}

type store struct {
	mu sync.RWMutex
	// max number of entries to hold simultaneously
	cap int64
	// number of the next entry to come (also number of entries processed since the beginning)
	entryNum  int64
	entries   []string
	formatter logging.Formatter
	levels    []logging.Level
}

// collect log lines into a single string, starting at from (inclusive)
// and ending at to (not inclusive)
func (s *store) collectLogs(from, to int64) []string {
	logs := make([]string, 0)
	for i := from; i < to; i++ {
		logs = append(logs, s.entries[i])
	}
	return logs
}

// GetLogs returns most recent log lines (up to cap log lines is stored
func (s *store) GetLogs() ([]string, int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.entryNum < s.cap {
		return s.collectLogs(0, s.entryNum), 0
	}
	idx := s.entryNum % s.cap
	logs := s.collectLogs(idx, s.cap)
	logs = append(logs, s.collectLogs(0, idx)...)
	return logs, s.entryNum - s.cap
}

// GetLogsSince returns entries with log_line > since. Line N (1-indexed) sits at (N-1) % cap,
// and requests older than the buffer get a non-zero dropped.
func (s *store) GetLogsSince(since int64) ([]string, int64, int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if since < 0 {
		since = 0
	}
	if since >= s.entryNum {
		return nil, 0, s.entryNum
	}

	var oldestAvailable int64 = 1
	if s.entryNum > s.cap {
		oldestAvailable = s.entryNum - s.cap + 1
	}

	startLine := since + 1
	var dropped int64
	if startLine < oldestAvailable {
		dropped = oldestAvailable - startLine
		startLine = oldestAvailable
	}

	logs := make([]string, 0, s.entryNum-startLine+1)
	for line := startLine; line <= s.entryNum; line++ {
		idx := (line - 1) % s.cap
		logs = append(logs, s.entries[idx])
	}
	return logs, dropped, s.entryNum
}

// Levels implements logging.Hook. See DefaultHookLevel for why it is not all levels.
func (s *store) Levels() []logging.Level {
	return s.levels
}

// Fire implements logging.Hook interface to process new log entry
// that we simply store
func (s *store) Fire(entry *logging.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.entryNum % s.cap
	e := entry.WithField(LogRealLineKey, s.entryNum+1)
	e.Level = entry.Level
	e.Message = entry.Message
	bs, err := s.formatter.Format(e)
	if err != nil {
		return err
	}
	s.entries[idx] = string(bs)
	s.entryNum++
	return nil
}
