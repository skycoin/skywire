//go:build windows && !withoutsystray && !tinygo

// Package visor pkg/visor/gui_windows.go c3-vis-core
package visor

import (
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
