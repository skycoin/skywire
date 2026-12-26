//go:build !windows && !(js && wasm)

// Package pty pkg/pty/exec_unix.go c3-vis-pty
//
// Unix helpers for Exec, kept apart so exec_gateway.go needs no build tags.

package pty

import (
	"os"
	"syscall"
)

// execSysProcAttr starts the command in a session, and so a process group, of its own.
func execSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// execGroupKill kills the command and the children in its process group.
func execGroupKill(p *os.Process) {
	_ = syscall.Kill(-p.Pid, syscall.SIGKILL) //nolint:errcheck
}

// defaultEnvSnapshot returns the host's current environment as a
// freshly-allocated slice. Used as the base for Exec's env merge.
func defaultEnvSnapshot() []string {
	return os.Environ()
}
