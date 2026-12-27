//go:build !js

// Package appcommon pkg/app/appcommon/log_store_native.go c2-vis-appsvc
//
// The bbolt-backed LogStore. bbolt does not compile on the TinyGo js/wasm
// target, so this file is native-only; the in-memory TinyGo store lives in
// log_store_js.go. The shared interface + NewProcLogger are in log_store.go.
package appcommon

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/bbolt"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/util/bbolthealth"
)

var re = regexp.MustCompile(`[\x{1b}\x{9b}][[\]()#;?]*(?:(?:(?:[a-zA-Z\d]*(?:;[a-zA-Z\d]*)*)?\x{7})|(?:(?:\d{1,4}(?:;\d{0,4})*)?[\dA-PRZcf-ntqry=><~]))`)

// newProcLogStore is the native (bbolt) backing store for NewProcLogger.
func newProcLogStore(conf ProcConfig) (LogStore, error) {
	return NewBBoltLogStore(conf.LogDBLoc, conf.AppName)
}

type bBoltLogStore struct {
	dbpath string
	bucket []byte
	mx     *sync.Mutex
	// linesAdded counts the lines since the last trim.
	linesAdded int
	linesMax   int
}

// logLinesMax is how many lines of an app are kept, up to about 17 MB. Older ones are dropped.
const logLinesMax = 20000

// shrunkSuffix names the smaller log file until it takes the place of the long one.
const shrunkSuffix = ".new"

// logFileLocks holds one mutex per log file for every store in this process. Android's
// bbolt locks with fcntl, which never blocks its own process (fcntl(2), record locking).
var logFileLocks sync.Map

// logFileLock is the mutex held around every bbolt open of path in this process.
func logFileLock(path string) *sync.Mutex {
	mx, _ := logFileLocks.LoadOrStore(filepath.Clean(path), new(sync.Mutex))
	return mx.(*sync.Mutex)
}

// NewBBoltLogStore returns a bbolt implementation of an app log store.
func NewBBoltLogStore(path, appName string) (LogStore, error) {
	mx := logFileLock(path)
	mx.Lock()
	defer mx.Unlock()

	// Repair-on-corrupt: bbolt panics from inside its batch goroutine
	// on a corrupt freelist page, which propagates up and crash-loops
	// the visor during InitConcurrent. Per-app log history is local
	// telemetry — recreate fresh on corruption instead of crashing.
	if err := bbolthealth.RepairIfCorrupt(path); err != nil {
		return nil, fmt.Errorf("appcommon: integrity-check %s: %w", path, err)
	}
	store := &bBoltLogStore{dbpath: path, bucket: []byte(appName), mx: mx, linesMax: logLinesMax}
	if err := store.bucketUpdate(func(*bbolt.Bucket) error { return nil }); err != nil {
		return nil, err
	}
	if store.shrink() != nil {
		_ = os.Remove(path + shrunkSuffix) //nolint:errcheck // the long file goes on as it was
	}
	// Older versions made the file readable for everybody.
	_ = os.Chmod(path, 0600) //nolint:errcheck
	return store, nil
}

// logFileWait is how long to wait for another process that has the log file open.
const logFileWait = 5 * time.Second

// open opens the log file. Call it with the lock held.
func (l *bBoltLogStore) open() (*bbolt.DB, error) {
	opts := *bbolt.DefaultOptions
	opts.Timeout = logFileWait
	return bbolt.Open(l.dbpath, 0600, &opts)
}

// bucketUpdate runs change on the app's bucket, which is made if missing. Call it with the
// lock held.
func (l *bBoltLogStore) bucketUpdate(change func(b *bbolt.Bucket) error) error {
	db, err := l.open()
	if err != nil {
		return err
	}
	return errors.Join(db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(l.bucket)
		if err != nil {
			return fmt.Errorf("failed to create bucket: %w", err)
		}
		return change(b)
	}), db.Close())
}

// lineAdd stores a line and drops the oldest now and then. Call it with the lock held.
func (l *bBoltLogStore) lineAdd(lineTime string, line []byte) error {
	return l.bucketUpdate(func(b *bbolt.Bucket) error {
		if err := linePut(b, lineTime, line); err != nil {
			return err
		}
		if l.linesAdded++; l.linesAdded < l.linesMax/10 {
			return nil
		}
		l.linesAdded = 0
		return linesTrim(b, l.linesMax)
	})
}

// linesTrim drops the oldest lines beyond the newest keep.
func linesTrim(b *bbolt.Bucket, keep int) error {
	var old [][]byte
	c := b.Cursor()
	k, _ := c.Last()
	for n := 1; k != nil; n++ {
		if n > keep {
			old = append(old, bytes.Clone(k))
		}
		k, _ = c.Prev()
	}
	for _, k := range old {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

// shrink writes the newest lines to a new file when there are too many. bbolt never gives
// space back to the disk. Call it with the lock held.
func (l *bBoltLogStore) shrink() error {
	db, err := l.open()
	if err != nil {
		return err
	}
	var keys, lines [][]byte
	var over bool
	err = db.View(func(tx *bbolt.Tx) error {
		c := tx.Bucket(l.bucket).Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			if over = len(keys) == l.linesMax; over {
				return nil
			}
			keys, lines = append(keys, bytes.Clone(k)), append(lines, bytes.Clone(v))
		}
		return nil
	})
	if err = errors.Join(err, db.Close()); err != nil || !over {
		return err
	}

	small := &bBoltLogStore{dbpath: l.dbpath + shrunkSuffix, bucket: l.bucket}
	if err := os.Remove(small.dbpath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := small.bucketUpdate(func(b *bbolt.Bucket) error {
		for i := len(keys) - 1; i >= 0; i-- {
			if err := b.Put(keys[i], lines[i]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return os.Rename(small.dbpath, l.dbpath)
}

// linePut stores line under its time. Lines of the same time get a counter behind it, which
// keeps their order.
func linePut(b *bbolt.Bucket, lineTime string, line []byte) error {
	key := []byte(lineTime)
	for i := 1; b.Get(key) != nil; i++ {
		key = fmt.Appendf(nil, "%s#%03d", lineTime, i)
	}
	return b.Put(key, line)
}

// Write implements io.Writer
func (l *bBoltLogStore) Write(p []byte) (n int, err error) {
	l.mx.Lock()
	defer l.mx.Unlock()

	// ensure there is at least timestamp long bytes
	if len(p) < len(timeLayout)+2 {
		return 0, io.ErrShortBuffer
	}

	// time in RFC3339Nano is between the bytes 1 and 36. This will change if other time layout is in use
	t := string(p[1 : 1+len(timeLayout)])
	if err := l.lineAdd(t, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Store implements LogStore
func (l *bBoltLogStore) Store(t time.Time, s string) error {
	l.mx.Lock()
	defer l.mx.Unlock()

	lineTime := t.In(time.Local).Format(timeLayout)
	return l.lineAdd(lineTime, []byte(s))
}

// LogsSince implements LogStore. A line of exactly that time is left out.
func (l *bBoltLogStore) LogsSince(t time.Time) ([]string, error) {
	l.mx.Lock()
	defer l.mx.Unlock()

	db, err := l.open()
	if err != nil {
		return nil, err
	}

	logs := make([]string, 0)
	err = db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(l.bucket)
		if b == nil {
			return nil
		}
		// The keys are the local time text the log lines start with, so a
		// time sent in another zone has to be spelled the same way.
		since := []byte(t.In(time.Local).Format(timeLayout))
		c := b.Cursor()
		k, v := c.Seek(since)
		if bytes.Equal(k, since) {
			k, v = c.Next()
		}
		for ; k != nil; k, v = c.Next() {
			logs = append(logs, string(v))
		}
		return nil
	})
	return logs, errors.Join(err, db.Close())
}

func (l *bBoltLogStore) Fire(entry *logging.Entry) error {
	l.mx.Lock()
	defer l.mx.Unlock()

	p, err := entry.String()
	if err != nil {
		return err
	}
	var substitution = ""
	str := re.ReplaceAllString(p, substitution)

	// ensure there is at least timestamp long bytes
	if len(p) < len(timeLayout)+2 {
		return io.ErrShortBuffer
	}

	// time in RFC3339Nano is between the bytes 1 and 36. This will change if other time layout is in use
	t, _, _ := strings.Cut(str[1:1+len(timeLayout)], "]")
	return l.lineAdd(t, []byte(str))
}

func (l *bBoltLogStore) Levels() []logging.Level {
	return logging.AllLevels
}

func (l *bBoltLogStore) Flush() error {
	return nil
}

// LogStoreFileOpen opens the log store an app left at path, so its logs can
// be read after it stopped. A missing file is an error, not a new store.
func LogStoreFileOpen(path, appName string) (LogStore, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return NewBBoltLogStore(path, appName)
}
