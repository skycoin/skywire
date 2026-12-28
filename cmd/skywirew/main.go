//go:build windows

// Package main cmd/skywirew/main.go c4-vis-cli
// skywirew starts the skywire.exe beside it with the same arguments and without a console
// window, as pythonw does for python. Build it with -ldflags "-H windowsgui".
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func main() {
	own, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(own), "skywire.exe"), os.Args[1:]...) //nolint:gosec
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		os.Exit(1)
	}
}
