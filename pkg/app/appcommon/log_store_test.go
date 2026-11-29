// Package appcommon pkg/app/appcommon/log_store_test.go c2-vis-appsvc
package appcommon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/0magnet/bbolt"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

func TestLogStore(t *testing.T) {
	p, err := os.CreateTemp("", "test-db")
	require.NoError(t, err)

	defer os.Remove(p.Name()) // nolint

	ls, err := NewBBoltLogStore(p.Name(), "foo")
	require.NoError(t, err)

	t3, err := time.Parse(time.RFC3339, "2000-03-01T00:00:00Z")
	require.NoError(t, err)

	err = ls.Store(t3, "foo")
	require.NoError(t, err)

	t1, err := time.Parse(time.RFC3339, "2000-01-01T00:00:00Z")
	require.NoError(t, err)

	err = ls.Store(t1, "bar")
	fmt.Println("original: ", t1.Format(time.RFC3339Nano))
	require.NoError(t, err)

	t2, err := time.Parse(time.RFC3339, "2000-02-01T00:00:00Z")
	require.NoError(t, err)

	err = ls.Store(t2, "middle")
	require.NoError(t, err)

	res, err := ls.LogsSince(t1)
	require.NoError(t, err)
	require.Len(t, res, 2)
	require.Contains(t, res[0], "middle")
	require.Contains(t, res[1], "foo")

	t4, err := time.Parse(time.RFC3339, "1999-02-01T00:00:00Z")
	require.NoError(t, err)
	res, err = ls.LogsSince(t4)
	require.NoError(t, err)
	require.Len(t, res, 3)
	require.Contains(t, res[0], "bar")
	fmt.Println("b_ :", res[0])
	require.Contains(t, res[1], "middle")
	require.Contains(t, res[2], "foo")
}

// An app's old proc can still log while its restart's proc starts. Both stores write one
// file, and on Android bbolt's fcntl lock does not keep them apart (bug: page already freed).
func TestBBoltLogStoreTwoProcsOfOneApp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vpn-client_log.db")
	conf := ProcConfig{AppName: "vpn-client", LogDBLoc: path}
	visorLog := logging.NewMasterLogger()
	visorLog.Out = io.Discard
	oldLog, oldStore := NewProcLogger(conf, visorLog)
	newLog, newStore := NewProcLogger(conf, visorLog)
	require.Same(t, oldStore.(*bBoltLogStore).mx, newStore.(*bBoltLogStore).mx)

	var wg sync.WaitGroup
	for _, procLog := range []*logging.MasterLogger{oldLog, newLog} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 300 {
				procLog.PackageLogger("proc:vpn-client").Infof("direct route to 10.0.%d.%d", i/256, i%256)
			}
		}()
	}
	wg.Wait()

	db, err := bbolt.Open(path, 0600, nil)
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		var problems []error
		for problem := range tx.Check() {
			problems = append(problems, problem)
		}
		return errors.Join(problems...)
	}))
}

func TestBBoltLogStoreLockPerFile(t *testing.T) {
	dir := t.TempDir()
	require.Same(t, logFileLock(filepath.Join(dir, "a_log.db")), logFileLock(dir+"/./a_log.db"))
	require.NotSame(t, logFileLock(filepath.Join(dir, "a_log.db")), logFileLock(filepath.Join(dir, "b_log.db")))
}
