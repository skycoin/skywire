//go:build windows && !tinygo

// Package hostservice pkg/hostservice/tray_windows.go c2-vis-service
package hostservice

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"
)

const trayRunValue = "SkywireTray"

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
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	launcher := filepath.Join(filepath.Dir(exe), "skywirew.exe")
	return key.SetStringValue(trayRunValue, windows.ComposeCommandLine([]string{launcher, "visor", "--systray-only"}))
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
