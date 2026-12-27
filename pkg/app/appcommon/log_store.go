// Package appcommon pkg/app/appcommon/log_store.go c2-vis-appsvc
package appcommon

import (
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

const (
	timeLayout = time.RFC3339Nano
)

// NewProcLogger returns an isolated MasterLogger per app, so apps do not cross-log. The
// store is bbolt on native builds and in memory on TinyGo.
func NewProcLogger(conf ProcConfig, mLog *logging.MasterLogger) (appLog *logging.MasterLogger, db LogStore) {
	db, storeErr := newProcLogStore(conf)
	if storeErr != nil {
		// A full disk or a damaged file must not keep the app from starting.
		db = newMemLogStore()
	}

	// A separate logger keeps one app's LogStore hook off other apps. The parent's settings
	// and hooks are copied so cross-cutting observers still see every app.
	appLog = logging.NewMasterLogger()
	appLog.SetLevel(mLog.GetLevel())
	appLog.Out = mLog.Out
	if mLog.Formatter != nil {
		appLog.Formatter = mLog.Formatter
	}
	for _, h := range mLog.HookList() {
		appLog.AddHook(h)
	}
	appLog.AddHook(db)
	if storeErr != nil {
		appLog.WithError(storeErr).Warnf("The log file of %s cannot be used, its lines are kept in memory only", conf.AppName)
	}

	return appLog, db
}

// TimestampFromLog is an utility function for retrieving the timestamp from a log. This function should be modified
// if the time layout is changed
func TimestampFromLog(logLine string) string {
	return strings.Split(logLine[1:1+len(timeLayout)], "]")[0]
}

// LogStore stores logs from apps, for later consumption from the hypervisor
type LogStore interface {
	// Write implements io.Writer
	Write(p []byte) (n int, err error)

	// Store saves given log in db
	Store(t time.Time, s string) error

	// LogSince returns logs since t. It is fast when the timestamp exists in the store, and
	// otherwise iterates the DB until it finds older entries.
	LogsSince(t time.Time) ([]string, error)

	Fire(entry *logging.Entry) error
	Levels() []logging.Level
	Flush() error
}
