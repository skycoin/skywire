//go:build !windows && !withoutsystray && !tinygo

// Package visor pkg/visor/gui_unix.go c3-vis-core
package visor

import (
	"cmp"
	"os"
	"strings"

	"github.com/skycoin/skywire/pkg/util/osutil"
)

func platformExecUninstall() error {
	return osutil.Run("/bin/bash", "-c", deinstallerPath)
}

// systemLangs is the language of the environment, as in zh-CN.
func systemLangs() string {
	lang, _, _ := strings.Cut(cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")), ".")
	return strings.ReplaceAll(lang, "_", "-")
}

// trayFirst is always true here, where the desktop starts one tray.
func trayFirst() bool { return true }
