//go:build !linux && !windows && !(js && wasm)

// Package pty pkg/pty/pty_shell_other.go c3-vis-pty
package pty

import "os"

// shellInProcessStart starts no shell in this process on this platform.
func (s *Pty) shellInProcessStart(string, []string, *WinSize, []string) (bool, error) {
	return false, nil
}

func shellSignalSend(*os.File, []byte, chan os.Signal) {}
