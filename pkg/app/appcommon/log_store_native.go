//go:build !js

// Package appcommon pkg/app/appcommon/log_store_native.go c2-vis-appsvc
//
// The bbolt-backed LogStore. bbolt does not compile on the TinyGo js/wasm
// target, so this file is native-only; the in-memory TinyGo store lives in
// log_store_tinygo.go. The shared interface + NewProcLogger are in log_store.go.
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
	bboltErrors "github.com/0magnet/bbolt/errors"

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
}

// logFileLocks holds one mutex per log file for every store in this process. Android's
// bbolt locks with fcntl, which never blocks its own process (fcntl(2), record locking).
var logFileLocks sync.Map

// logFileLock is the mutex held around every bbolt open of path in this process.
func logFileLock(path string) *sync.Mutex {
	mx, _ := logFileLocks.LoadOrStore(filepath.Clean(path), new(sync.Mutex))
	return mx.(*sync.Mutex)
}

// NewBBoltLogStore returns a bbolt implementation of an app log store.
func NewBBoltLogStore(path, appName string) (_ LogStore, err error) {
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
	db, err := bbolt.Open(path, 0606, nil)
	if err != nil {
		return nil, err
	}

	defer func() {
		cErr := db.Close()
		err = cErr
	}()

	b := []byte(appName)
	err = db.Update(func(tx *bbolt.Tx) error {
		if _, err := tx.CreateBucketIfNotExists(b); err != nil {
			return fmt.Errorf("failed to create bucket: %w", err)
		}

		return nil
	})

	if err != nil && !errors.Is(err, bboltErrors.ErrBucketExists) {
		return nil, err
	}

	return &bBoltLogStore{
		dbpath: path,
		bucket: b,
		mx:     mx,
	}, nil
}

// Write implements io.Writer
func (l *bBoltLogStore) Write(p []byte) (n int, err error) {
	l.mx.Lock()
	defer l.mx.Unlock()

	// ensure there is at least timestamp long bytes
	if len(p) < len(timeLayout)+2 {
		return 0, io.ErrShortBuffer
	}

	db, err := bbolt.Open(l.dbpath, 0600, nil)
	if err != nil {
		return 0, err
	}

	defer func() {
		if closeErr := db.Close(); err == nil {
			err = closeErr
		}
	}()

	// time in RFC3339Nano is between the bytes 1 and 36. This will change if other time layout is in use
	t := p[1 : 1+len(timeLayout)]

	err = db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(l.bucket)
		return b.Put(t, p)
	})

	if err != nil {
		return 0, err
	}

	return len(p), nil
}

// Store implements LogStore
func (l *bBoltLogStore) Store(t time.Time, s string) (err error) {
	l.mx.Lock()
	defer l.mx.Unlock()

	db, err := bbolt.Open(l.dbpath, 0600, nil)
	if err != nil {
		return err
	}

	defer func() {
		cErr := db.Close()
		err = cErr
	}()

	parsedTime := []byte(t.In(time.Local).Format(timeLayout))

	return db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(l.bucket)
		return b.Put(parsedTime, []byte(s))
	})
}

// LogSince implements LogStore
func (l *bBoltLogStore) LogsSince(t time.Time) (logs []string, err error) {
	l.mx.Lock()
	defer l.mx.Unlock()

	db, err := bbolt.Open(l.dbpath, 0600, nil)
	if err != nil {
		return nil, err
	}

	defer func() {
		cErr := db.Close()
		err = cErr
	}()

	logs = make([]string, 0)

	err = db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket(l.bucket)
		// The keys are the local time text the log lines start with, so a
		// time sent in another zone has to be spelled the same way.
		parsedTime := []byte(t.In(time.Local).Format(timeLayout))
		c := b.Cursor()

		v := b.Get(parsedTime)
		if v == nil {
			logs = iterateFromBeginning(c, parsedTime)
			return nil
		}
		c.Seek(parsedTime)
		logs = iterateFromKey(c)
		return nil
	})

	return logs, err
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

	db, err := bbolt.Open(l.dbpath, 0600, nil)
	if err != nil {
		return err
	}

	defer func() {
		if closeErr := db.Close(); err == nil {
			err = closeErr
		}
	}()

	// time in RFC3339Nano is between the bytes 1 and 36. This will change if other time layout is in use
	t, _, _ := strings.Cut(str[1:1+len(timeLayout)], "]")
	err = db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(l.bucket)
		if b == nil {
			// Bucket doesn't exist, create it
			var createErr error
			b, createErr = tx.CreateBucketIfNotExists(l.bucket)
			if createErr != nil {
				return createErr
			}
		}
		return b.Put([]byte(t), []byte(str))
	})

	if err != nil {
		return err
	}
	return nil
}

func (l *bBoltLogStore) Levels() []logging.Level {
	return logging.AllLevels
}

func (l *bBoltLogStore) Flush() error {
	return nil
}

func iterateFromKey(c *bbolt.Cursor) []string {
	logs := make([]string, 0)

	for k, v := c.Next(); k != nil; k, v = c.Next() {
		logs = append(logs, string(v))
	}

	return logs
}

func iterateFromBeginning(c *bbolt.Cursor, parsedTime []byte) []string {
	logs := make([]string, 0)

	for k, v := c.First(); k != nil; k, v = c.Next() {
		if bytes.Compare(k, parsedTime) < 0 {
			continue
		}

		logs = append(logs, string(v))
	}

	return logs
}

// LogStoreFileOpen opens the log store an app left at path, so its logs can
// be read after it stopped. A missing file is an error, not a new store.
func LogStoreFileOpen(path, appName string) (LogStore, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return NewBBoltLogStore(path, appName)
}
