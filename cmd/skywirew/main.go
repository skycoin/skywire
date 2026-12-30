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

// iconArg is the argument of the desktop and Start menu icons.
const iconArg = "icon"

const pageURL = "http://127.0.0.1:8000"

func main() {
	own, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	dir := filepath.Dir(own)
	if len(os.Args) == 2 && os.Args[1] == iconArg {
		err = iconOpen(dir)
	} else {
		err = skywireCommand(dir, os.Args[1:]...).Start()
	}
	if err != nil {
		os.Exit(1)
	}
}

func skywireCommand(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(dir, "skywire.exe"), args...) //nolint:gosec
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

// iconOpen shows the page and the tray icon of a running service. Without one skywire.bat
// starts the visor in a window, as closing that window stops it.
func iconOpen(dir string) error {
	if skywireCommand(dir, "service", "status").Run() != nil &&
		skywireCommand(dir, "service", "status", "--user").Run() != nil {
		return shellOpen(filepath.Join(dir, "skywire.bat"), dir)
	}
	if err := skywireCommand(dir, "visor", "--systray-only").Start(); err != nil {
		return err
	}
	return shellOpen(pageURL, dir)
}

func shellOpen(target, dir string) error {
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, file, nil, cwd, windows.SW_SHOWNORMAL)
}
