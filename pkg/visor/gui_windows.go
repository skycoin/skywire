//go:build windows && !withoutsystray && !tinygo

// Package visor pkg/visor/gui_windows.go c3-vis-core
package visor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/skycoin/skywire/pkg/util/osutil"
)

const iconName = "icon.ico"

func localDataPath() string {
	return os.Getenv("LOCALDATA")
}

func deinstallerPath() string {
	return filepath.Join(localDataPath(), "skywire", "deinstaller.ps1")
}

func platformExecUninstall() error {
	return osutil.Run("pwsh", "-c", deinstallerPath())
}

func checkIsPackage() bool {
	_, err := os.Stat(deinstallerPath())
	return err == nil
}

// systemLangs lists the display languages of Windows, the preferred one first.
func systemLangs() string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return ""
	}
	return strings.Join(langs, ",")
}

func isRoot() bool {
	return false
}

// trayFirst reports whether no other tray runs in this login. Each click on the icon
// starts one. The event it makes lives as long as this process.
func trayFirst() bool {
	name, err := windows.UTF16PtrFromString(`Local\SkywireTray`)
	if err != nil {
		return true
	}
	_, err = windows.CreateEvent(nil, 1, 0, name)
	return !errors.Is(err, windows.ERROR_ALREADY_EXISTS)
}
