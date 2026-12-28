//go:build windows && !tinygo

// Package hostservice pkg/hostservice/user_windows.go c2-vis-service
package hostservice

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/skycoin/skywire/pkg/skyenv"
)

// The Run key starts the service of a user at login. It needs no rights, and the task manager
// shows it with a switch under its startup apps, which a scheduled task has not.
const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run` // the switch in the task manager
	runValue    = "Skywire"
)

var errOtherVisor = errors.New("a visor runs already, started with the icon or as the service of the computer")

// userFolder holds the skywire.conf and the log of the service of the current user.
func userFolder() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	folder := filepath.Join(base, "Skywire")
	return folder, os.MkdirAll(folder, 0o700)
}

// userEventName names an event that exists while the service of the user runs, and that
// ends it when it is set.
func userEventName() (*uint16, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.UTF16PtrFromString(`Global\SkywireUserService-` + user.User.Sid.String())
}

// userStopContext returns a context that ends when userStop is called, or an error when
// the service of the user runs already.
func userStopContext() (context.Context, func(), error) {
	name, err := userEventName()
	if err != nil {
		return nil, nil, err
	}
	event, err := windows.CreateEvent(nil, 1, 0, name)
	if err != nil {
		if event != 0 {
			windows.CloseHandle(event) //nolint:errcheck,gosec
		}
		return nil, nil, fmt.Errorf("the service of this user runs already: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		windows.WaitForSingleObject(event, windows.INFINITE) //nolint:errcheck,gosec
		cancel()
	}()
	return ctx, func() { windows.CloseHandle(event) }, nil //nolint:errcheck,gosec
}

// userEventOpen reports a nil handle when the service of the user does not run.
func userEventOpen(access uint32) (windows.Handle, error) {
	name, err := userEventName()
	if err != nil {
		return 0, err
	}
	event, err := windows.OpenEvent(access, false, name)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, nil
	}
	return event, err
}

func userRunning() (bool, error) {
	event, err := userEventOpen(windows.SYNCHRONIZE)
	if err != nil || event == 0 {
		return false, err
	}
	return true, windows.CloseHandle(event)
}

func userWait(running bool) error {
	for end := time.Now().Add(changeTimeout); time.Now().Before(end); time.Sleep(changePoll) {
		if now, err := userRunning(); err != nil || now == running {
			return err
		}
	}
	return fmt.Errorf("the service of this user did not change after %s", changeTimeout)
}

// userLoginLine starts the service of the user at login. The skywirew.exe of the installer
// opens no console window.
func userLoginLine() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	launcher := filepath.Join(filepath.Dir(exe), "skywirew.exe")
	if _, err := os.Stat(launcher); err != nil {
		return "", fmt.Errorf("the start at login needs the skywirew.exe of the installer: %w", err)
	}
	return windows.ComposeCommandLine([]string{launcher, "service", "run"}), nil
}

func userStart() error {
	if running, err := userRunning(); err != nil || running {
		return err
	}
	if conn, err := net.DialTimeout("tcp", skyenv.RPCAddr, time.Second); err == nil {
		return errors.Join(errOtherVisor, conn.Close())
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "service", "run") //nolint:gosec
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return errors.Join(cmd.Process.Release(), userWait(true))
}

func userStop() error {
	event, err := userEventOpen(windows.EVENT_MODIFY_STATE)
	if err != nil || event == 0 {
		return err
	}
	if err := errors.Join(windows.SetEvent(event), windows.CloseHandle(event)); err != nil {
		return err
	}
	return userWait(false)
}

func userEnable() error {
	line, err := userLoginLine()
	if err != nil {
		return err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close() //nolint:errcheck
	if err := key.SetStringValue(runValue, line); err != nil {
		return err
	}
	return valueDelete(approvedKey)
}

func valueDelete(path string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close() //nolint:errcheck
	if err := key.DeleteValue(runValue); !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func userStatus() (Status, error) {
	running, err := userRunning()
	if err != nil {
		return Status{}, err
	}
	status := Status{Running: running, Boot: userAtLogin(), State: "stopped"}
	if running {
		status.State = "running"
	}
	return status, nil
}

func userAtLogin() bool {
	run, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer run.Close() //nolint:errcheck
	if _, _, err := run.GetStringValue(runValue); err != nil {
		return false
	}
	approved, err := registry.OpenKey(registry.CURRENT_USER, approvedKey, registry.QUERY_VALUE)
	if err != nil {
		return true
	}
	defer approved.Close() //nolint:errcheck
	// The task manager writes an odd first byte when the user switches it off.
	flags, _, err := approved.GetBinaryValue(runValue)
	return err != nil || len(flags) == 0 || flags[0]&1 == 0
}

// visorProcess lets visorStop reach the visor and not this process.
func visorProcess() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

func visorStop(visor *os.Process) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(visor.Pid)) //nolint:gosec
}
