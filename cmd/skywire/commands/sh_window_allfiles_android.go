//go:build android && cgo

// Package commands cmd/skywire/commands/sh_window_allfiles_android.go c4-vis-cli
package commands

// #include <android/api-level.h>
import "C"

import (
	"os"
	"path/filepath"
	"time"

	"github.com/0magnet/gio/app"
	_ "github.com/0magnet/gio/app/permission/allfiles" // declares MANAGE_EXTERNAL_STORAGE in the APK
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
)

// allFilesAskedFile records that the app has opened the "All files access"
// page once, so later starts do not open it again.
const allFilesAskedFile = "skywire-all-files-asked"

// allFilesAccessPageAPILevel is Android 11, which added the "All files access" page.
// https://developer.android.com/reference/android/provider/Settings#ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION
const allFilesAccessPageAPILevel = 30

// storagePermission is the runtime permission that gives Android 10 and
// earlier the shared storage, with the manifest's requestLegacyExternalStorage
// on Android 10. Asking for it grants its group, READ_EXTERNAL_STORAGE too.
const storagePermission = "android.permission.WRITE_EXTERNAL_STORAGE"

// storagePermissionWait is how long allFilesAskOnce waits for the window to
// come to the front before it asks for storagePermission.
const storagePermissionWait = 3 * time.Second

// allFilesAskOnce asks for this app's access to the shared storage at a
// start without it. Android 11 and later grant it on the "All files access"
// page, opened once. Earlier versions grant it in a dialog, asked at each
// start until the user grants it or picks "Don't ask again". Without it a pty
// fs mount of the phone shows only the app's own files.
func allFilesAskOnce() {
	if app.AllFilesAccess() {
		return
	}
	if int(C.android_get_device_api_level()) < allFilesAccessPageAPILevel {
		time.Sleep(storagePermissionWait)
		storagePermissionAsk(nil)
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

// storagePermissionAsk shows the storage permission dialog of Android 10 and
// earlier, logs the answer and sends it to answered when that is not nil.
func storagePermissionAsk(answered chan<- bool) {
	log := logging.MustGetLogger("files_access")
	err := app.PermissionRequest(storagePermission, func(granted bool) {
		log.WithField("granted", granted).Info("Storage permission answered.")
		if answered != nil {
			answered <- granted
		}
	})
	if err != nil {
		log.WithError(err).Warn("Could not ask for the storage permission.")
		if answered != nil {
			answered <- false
		}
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
		"opens the settings page that grants it when not. Before Android 11 it asks for\n" +
		"the storage permission, and opens the app's settings when the dialog is refused.\n" +
		"With it a pty fs mount of this phone shows its shared storage, /sdcard, and not\n" +
		"only the app's own files.",
	Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		if app.AllFilesAccess() {
			cmdutil.Println("All files access is granted.") //nolint:errcheck
			return nil
		}
		if int(C.android_get_device_api_level()) < allFilesAccessPageAPILevel {
			answered := make(chan bool, 1)
			storagePermissionAsk(answered)
			if <-answered {
				cmdutil.Println("Storage permission granted.") //nolint:errcheck
				return nil
			}
			cmdutil.Println("Storage permission refused. Opening the app's settings; allow Storage under Permissions.") //nolint:errcheck
			return app.AllFilesAccessRequest()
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
