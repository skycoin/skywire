//go:build windows

// Package pty pkg/pty/exec_windows.go c3-vis-pty
// Windows helpers for Exec. Cancel kills only the immediate process, since killing the group
// would need jobobject APIs.

package pty

import (
	"os"
	"syscall"
)

// execSysProcAttr returns nil on Windows, so child processes are not killed on cancel.
func execSysProcAttr() *syscall.SysProcAttr {
	return nil
}

// execGroupKill does nothing: the context already kills the command itself.
func execGroupKill(*os.Process) {}

// defaultEnvSnapshot returns the host's current environment.
func defaultEnvSnapshot() []string {
	return os.Environ()
}
