// Package services pkg/services/loglevel.go c3-vis-appsvc
//
// Per-service log levels. When `skywire svc run` hosts several services, each gets its own
// logger so one block's "log_level" does not set the whole process.
package services

import (
	"sync/atomic"

	"github.com/skycoin/skywire/pkg/logging"
)

// hosted is the number of services this process runs. Zero, when setHosted is never called,
// means a single-service binary.
var hosted atomic.Int32

// setHosted records how many services this process hosts. Run calls it
// before building anything.
func setHosted(n int) { hosted.Store(int32(n)) } //nolint:gosec

// NewLogger returns the logger for a block's log_level. A bad level warns and uses info. A
// lone service sets the global level too, else only its own logger.
func NewLogger(tag, level string) *logging.Logger {
	logger := logging.MustGetLogger(tag)
	if level == "" {
		return logger
	}
	lvl := parseLevel(logger, tag, level)
	if hosted.Load() > 1 {
		return logging.ScopedLogger(tag, lvl)
	}
	logging.SetLevel(lvl)
	return logger
}

// parseLevel converts level and warns if it is not a level name. The result is usable either
// way, falling back to info.
func parseLevel(logger *logging.Logger, tag, level string) logging.Level {
	lvl, err := logging.LevelFromString(level)
	if err != nil {
		logger.WithError(err).Warnf("%s: bad log_level %q; logging at %q instead", tag, level, lvl)
	}
	return lvl
}

// sharedLogLevel returns the quietest level any block asked for, for the shared global
// logger, and whether any did. Block build order does not affect it.
func sharedLogLevel(log *logging.Logger, file File) (logging.Level, bool) {
	var (
		quietest logging.Level
		found    bool
	)
	for _, b := range file.Services {
		if b.LogLevel == "" {
			continue
		}
		lvl := parseLevel(log, b.Label(), b.LogLevel)
		if !found || lvl < quietest {
			quietest, found = lvl, true
		}
	}
	return quietest, found
}

// SharedProcess tells the services that their process hosts more than them,
// such as a visor, so a block's log_level stays scoped to that block.
func SharedProcess() {
	if hosted.Load() < 2 {
		hosted.Store(2)
	}
}
