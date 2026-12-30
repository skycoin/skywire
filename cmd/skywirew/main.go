//go:build windows

// Package main cmd/skywirew/main.go c4-vis-cli
// skywirew starts the skywire.exe beside it with the same arguments and without a console
// window, as pythonw does for python. Build it with -ldflags "-H windowsgui".
package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// iconArg is the argument of the desktop and Start menu icons.
const iconArg = "icon"

const (
	pageAddr = "127.0.0.1:8000"
	pageURL  = "http://" + pageAddr
	pageWait = time.Minute

	// serviceExitStopped is the exit code of "skywire service status" for a stopped service.
	serviceExitStopped = 3
)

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

// iconOpen shows the page and the tray icon of the service, and starts it when it is stopped.
// Without a service skywire.bat starts the visor in a window, as closing that window stops it.
func iconOpen(dir string) error {
	serviceErr := skywireCommand(dir, "service", "status").Run()
	userText, userErr := skywireCommand(dir, "service", "status", "--user").Output()
	var startErr error
	switch {
	case serviceErr == nil || userErr == nil:
	case strings.Contains(string(userText), "starts at boot"):
		startErr = skywireCommand(dir, "service", "start", "--user").Run()
	case exitCode(serviceErr) == serviceExitStopped:
		startErr = shellRun("runas", filepath.Join(dir, "skywirew.exe"), "service start", dir)
	default:
		return shellRun("open", filepath.Join(dir, "skywire.bat"), "", dir)
	}
	// The tray icon says that Skywire is not running, and can start it, when the start failed.
	if err := errors.Join(startErr, skywireCommand(dir, "visor", "--systray-only").Start()); err != nil {
		return err
	}
	if !pageAnswers() {
		return errors.New("the page does not answer")
	}
	return shellRun("open", pageURL, "", dir)
}

func exitCode(err error) int {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}
	return -1
}

func pageAnswers() bool {
	for end := time.Now().Add(pageWait); time.Now().Before(end); time.Sleep(time.Second) {
		if conn, err := net.DialTimeout("tcp", pageAddr, time.Second); err == nil {
			return conn.Close() == nil
		}
	}
	return false
}

// shellRun opens target as a click does. The verb "runas" asks for administrator rights.
func shellRun(verb, target, args, dir string) error {
	var texts [4]*uint16
	for i, text := range []string{verb, target, args, dir} {
		var err error
		if texts[i], err = windows.UTF16PtrFromString(text); err != nil {
			return err
		}
	}
	return windows.ShellExecute(0, texts[0], texts[1], texts[2], texts[3], windows.SW_SHOWNORMAL)
}
