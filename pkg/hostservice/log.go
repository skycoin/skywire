//go:build (windows && !tinygo) || darwin

// Package hostservice pkg/hostservice/log.go c2-vis-service
package hostservice

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	logSizeMax     = 50 << 20
	logCheckEvery  = 10 * time.Minute
	stopTimeout    = 30 * time.Second // as TimeoutSec in init/skywire.service
	otherVisorPoll = 5 * time.Second
)

// logOpen sends everything the process prints to path, a crash of the Go runtime included.
func logOpen(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640) //nolint:gosec
	if err != nil {
		return err
	}
	if err := stdRedirect(file); err != nil {
		return err
	}
	os.Stdout, os.Stderr = file, file
	logTrim(path, logSizeMax)
	go func() {
		for range time.Tick(logCheckEvery) {
			logTrim(path, logSizeMax)
		}
	}()
	return nil
}

// logTrim empties the log once it is over sizeMax, as the macOS package does.
func logTrim(path string, sizeMax int64) {
	if info, err := os.Stat(path); err == nil && info.Size() > sizeMax {
		if err := os.Truncate(path, 0); err != nil {
			fmt.Fprintln(os.Stderr, "cannot trim the log:", err) //nolint:errcheck
		}
	}
}

func otherVisorWait(ctx context.Context, addr string) {
	for told := false; ctx.Err() == nil; told = true {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return
		}
		conn.Close() //nolint:errcheck,gosec
		if !told {
			fmt.Fprintln(os.Stderr, "another visor runs at", addr, "- waiting until it is closed") //nolint:errcheck
		}
		select {
		case <-ctx.Done():
		case <-time.After(otherVisorPoll):
		}
	}
}
