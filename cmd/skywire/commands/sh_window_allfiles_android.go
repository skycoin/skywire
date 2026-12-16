//go:build android && cgo

// Package commands cmd/skywire/commands/sh_window_allfiles_android.go c4-vis-cli
package commands

// #include <android/api-level.h>
import "C"

import (
	"os"
	"path/filepath"

	"github.com/0magnet/gio/app"
	_ "github.com/0magnet/gio/app/permission/allfiles" // declares MANAGE_EXTERNAL_STORAGE in the APK
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// allFilesAskedFile records that the app has opened the "All files access"
// page once, so later starts do not open it again.
const allFilesAskedFile = "skywire-all-files-asked"

// allFilesAccessPageAPILevel is Android 11, which added the "All files access" page.
// https://developer.android.com/reference/android/provider/Settings#ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION
const allFilesAccessPageAPILevel = 30

// allFilesAskOnce opens the system's "All files access" page for this app
// at its first start without it. Without it a pty fs mount of the phone shows
// only the app's own files.
func allFilesAskOnce() {
	if int(C.android_get_device_api_level()) < allFilesAccessPageAPILevel {
		return
	}
	if app.AllFilesAccess() {
		return
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	marker := filepath.Join(dir, allFilesAskedFile)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if app.AllFilesAccessRequest() == nil {
		_ = os.WriteFile(marker, nil, 0o600) //nolint:errcheck // asked again next start
	}
}

// androidCmd holds the commands of the Android app.
var androidCmd = &cobra.Command{
	Use:   "android",
	Short: "settings of the Android app",
}

var androidFilesAccessCmd = &cobra.Command{
	Use:   "files-access",
	Short: "let the app read and write all the phone's files",
	Long: "files-access reports whether the app has Android's \"All files access\", and\n" +
		"opens the settings page that grants it when not. With it a pty fs mount of\n" +
		"this phone shows its shared storage, /sdcard, and not only the app's own files.",
	Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		if app.AllFilesAccess() {
			cmdutil.Println("All files access is granted.") //nolint:errcheck
			return nil
		}
		cmdutil.Println("All files access is not granted. Opening its settings page; turn it on for skywire.") //nolint:errcheck
		return app.AllFilesAccessRequest()
	},
}

// androidCommandsAdd puts the Android app's commands in the tree.
func androidCommandsAdd() {
	androidCmd.AddCommand(androidFilesAccessCmd)
	RootCmd.AddCommand(androidCmd)
}
