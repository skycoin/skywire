//go:build windows && !tinygo

// Package winupdate pkg/winupdate/start_windows.go c3-vis-update
package winupdate

import (
	_ "embed" // install.cmd
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/hostservice"
	"github.com/skycoin/skywire/pkg/releasesig"
)

//go:embed install.cmd
var installScript string

// createNoWindow gives the script its own hidden console, so it outlives the
// console of the visor.
// https://learn.microsoft.com/windows/win32/procthread/process-creation-flags
const createNoWindow = 0x08000000

// New returns an updater for the running program, or nil when it was not
// installed by the Windows installer, or the visor has no rights to run that.
func New(version string, visorStop func()) (*Updater, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(executable)
	for _, name := range []string{"skywire.bat", "skywire-autoconfig.bat"} {
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
	}
	trusted, err := releasesig.TrustedKeys()
	if err != nil {
		return nil, err
	}
	if hostservice.Started() {
		visorStop = func() {} // the installer stops the service, and starts it again
	}
	return &Updater{
		Version:     version,
		Arch:        runtime.GOARCH,
		Dir:         filepath.Join(dir, "update"),
		ReleasesURL: ReleasesURL,
		Trusted:     trusted,
		HTTP:        &http.Client{},
		Start:       scriptStart,
		VisorStop:   visorStop,
	}, nil
}

// scriptStart writes install.cmd to dir and starts it without waiting.
func scriptStart(dir string) error {
	if err := os.Remove(filepath.Join(dir, resultFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// cmd.exe reads labels and blocks reliably only with CRLF line ends.
	script := strings.ReplaceAll(strings.ReplaceAll(installScript, "\r\n", "\n"), "\n", "\r\n")
	if err := os.WriteFile(filepath.Join(dir, "install.cmd"), []byte(script), 0o600); err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "install.cmd") //nolint:gosec
	cmd.Dir = dir
	cmd.Env = appcommon.EnvironWithoutInternalApps()
	if hostservice.Started() {
		cmd.Env = append(cmd.Env, "SKYWIRE_SERVICE="+hostservice.Name)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
