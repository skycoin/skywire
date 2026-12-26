//go:build !windows && !(js && wasm)

// Package pty pkg/pty/exec_unix.go c3-vis-pty
//
// Unix helpers for Exec, kept apart so exec_gateway.go needs no build tags.

package pty

import (
	"os"
	"syscall"
)

// execSysProcAttr uses Setsid so that the SIGKILL on cancel also reaches children that would
// otherwise be orphaned.
func execSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// defaultEnvSnapshot returns the host's current environment as a
// freshly-allocated slice. Used as the base for Exec's env merge.
func defaultEnvSnapshot() []string {
	return os.Environ()
}
