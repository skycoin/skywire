//go:build js && wasm

// Package pty pkg/pty/pty_js.go c3-vis-pty
//
// js/wasm helpers. A browser has no pty or processes, so the host runs a websh session.
package pty

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// Errors mirrored from the platform pty hosts.
var (
	ErrPtyAlreadyRunning = errors.New("a pty session is already running")
	ErrPtyNotRunning     = errors.New("no active pty session")
)

// DefaultCLIAddr gets the default cli address (temp address).
func DefaultCLIAddr() string {
	return filepath.Join(os.TempDir(), "pty.sock")
}

// uiWinSize returns the initial pty window size and environment for a web
// terminal (mirrors the platform variants; no host terminal to measure).
func (ui *UI) uiWinSize() (*WinSize, []string, error) {
	return &WinSize{Rows: wsRows, Cols: wsCols}, []string{"TERM=xterm-256color"}, nil
}

// mergeEnv mirrors the native helper: override wins per KEY=VALUE key.
func mergeEnv(base, override []string) []string {
	if len(override) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(override))
	seen := make(map[string]struct{}, len(override))
	key := func(kv string) string {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				return kv[:i]
			}
		}
		return kv
	}
	for _, kv := range override {
		seen[key(kv)] = struct{}{}
	}
	for _, kv := range base {
		if _, ok := seen[key(kv)]; !ok {
			out = append(out, kv)
		}
	}
	return append(out, override...)
}

// terminalSize is the size the shell running this instance exports, or nil.
func terminalSize(...any) *WinSize {
	cols, _ := strconv.ParseUint(os.Getenv("COLUMNS"), 10, 16) //nolint:errcheck // 0 is not known
	rows, _ := strconv.ParseUint(os.Getenv("LINES"), 10, 16)   //nolint:errcheck // as above
	if cols == 0 || rows == 0 {
		return nil
	}
	return terminalSizeOf(uint16(cols), uint16(rows))
}

// prepareStdin: stdin is not a terminal in wasm; nothing to set raw.
func (cli *CLI) prepareStdin() (restore func(), err error) {
	return func() {}, nil
}

// execSysProcAttr: no processes to configure on js/wasm.
func execSysProcAttr() *syscall.SysProcAttr { return nil }

// execGroupKill: no processes to kill on js/wasm.
func execGroupKill(*os.Process) {}

// defaultEnvSnapshot mirrors the native helper.
func defaultEnvSnapshot() []string { return os.Environ() }
