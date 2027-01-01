//go:build windows && !tinygo

// Package hostservice pkg/hostservice/tray_windows.go c2-vis-service
package hostservice

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/shirou/gopsutil/v3/process"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	trayRunValue = "SkywireTray"
	trayFlag     = "--systray-only"

	// trayResumeKey holds the sessions whose tray icon an update closes.
	trayResumeKey   = registryKey + `\TrayResume`
	trayResumeValue = "Sessions"
	// trayResumeAgeMax keeps an update that never ended from opening icons days later.
	trayResumeAgeMax = time.Hour
)

// trayLine opens the tray icon, without a console window.
func trayLine() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	launcher := filepath.Join(filepath.Dir(exe), "skywirew.exe")
	return windows.ComposeCommandLine([]string{launcher, "visor", trayFlag}), nil
}

// trayAtLoginSet shows the tray icon at each login of any user while the service starts at
// boot. A service has no desktop, so it cannot show the icon itself.
func trayAtLoginSet(on bool) error {
	key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close() //nolint:errcheck
	if !on {
		if err := key.DeleteValue(trayRunValue); !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	line, err := trayLine()
	if err != nil {
		return err
	}
	return key.SetStringValue(trayRunValue, line)
}

// traySessions returns the login sessions that show the tray icon.
func traySessions() ([]string, error) {
	processes, err := process.Processes()
	if err != nil {
		return nil, err
	}
	var sessions []string
	for _, p := range processes {
		// A process that ended meanwhile, or that this user cannot read, shows no icon to keep.
		if name, err := p.Name(); err != nil || !strings.EqualFold(name, "skywire.exe") {
			continue
		}
		if args, err := p.CmdlineSlice(); err != nil || !slices.Contains(args, trayFlag) {
			continue
		}
		var session uint32
		if err := windows.ProcessIdToSessionId(uint32(p.Pid), &session); err != nil { //nolint:gosec
			continue
		}
		if text := strconv.FormatUint(uint64(session), 10); !slices.Contains(sessions, text) {
			sessions = append(sessions, text)
		}
	}
	return sessions, nil
}

// trayPause notes the open tray icons, which the installer closes, for trayResume.
func trayPause() error {
	sessions, err := traySessions()
	if err != nil {
		return err
	}
	return traySessionsSave(sessions)
}

func traySessionsSave(sessions []string) error {
	key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, trayResumeKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close() //nolint:errcheck
	return key.SetStringsValue(trayResumeValue, sessions)
}

// traySessionsTake returns the sessions of traySessionsSave once.
func traySessionsTake() ([]string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, trayResumeKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer key.Close() //nolint:errcheck
	sessions, _, readErr := key.GetStringsValue(trayResumeValue)
	info, statErr := key.Stat()
	err = errors.Join(readErr, statErr, registry.DeleteKey(registry.LOCAL_MACHINE, trayResumeKey))
	if err != nil || time.Since(info.ModTime()) > trayResumeAgeMax {
		return nil, err
	}
	return sessions, nil
}

// trayResume opens the tray icons that trayPause noted. Only the LocalSystem account can.
func trayResume() error {
	sessions, err := traySessionsTake()
	if err != nil {
		return err
	}
	for _, text := range sessions {
		session, parseErr := strconv.ParseUint(text, 10, 32)
		if parseErr == nil {
			parseErr = trayOpen(uint32(session))
		}
		if parseErr != nil {
			err = errors.Join(err, fmt.Errorf("the tray icon of session %s: %w", text, parseErr))
		}
	}
	return err
}

// trayOpen opens the tray icon as the user of session, with the rights of a click. Nobody
// gets an icon after a logoff, and a second icon in a session closes itself.
func trayOpen(session uint32) error {
	var token windows.Token
	err := windows.WTSQueryUserToken(session, &token)
	if errors.Is(err, windows.ERROR_NO_TOKEN) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer token.Close() //nolint:errcheck
	text, err := trayLine()
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return err
	}
	var environment *uint16
	if err := windows.CreateEnvironmentBlock(&environment, token, false); err != nil {
		return err
	}
	defer windows.DestroyEnvironmentBlock(environment) //nolint:errcheck
	startup := windows.StartupInfo{Desktop: desktop}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var started windows.ProcessInformation
	if err := windows.CreateProcessAsUser(token, nil, line, nil, nil, false,
		windows.CREATE_UNICODE_ENVIRONMENT, environment, nil, &startup, &started); err != nil {
		return err
	}
	return errors.Join(windows.CloseHandle(started.Thread), windows.CloseHandle(started.Process))
}

// startTypeSet sets when the service starts, and the tray icon with it.
func startTypeSet(kind uint32) func(*mgr.Service) error {
	return func(service *mgr.Service) error {
		err := windows.ChangeServiceConfig(service.Handle, windows.SERVICE_NO_CHANGE, kind,
			windows.SERVICE_NO_CHANGE, nil, nil, nil, nil, nil, nil, nil)
		if err != nil {
			return err
		}
		return trayAtLoginSet(kind == mgr.StartAutomatic)
	}
}
