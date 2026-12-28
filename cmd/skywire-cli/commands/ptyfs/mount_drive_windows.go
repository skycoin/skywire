//go:build windows

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_drive_windows.go c4-vis-cli
package cliptyfs

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

const driveTargetUse = "<drive>"

const driveNotes = `  skywire cli pty fs mount <pk> X:

Run it in a normal terminal. A drive made in an administrator terminal does not
show in Explorer.

Windows opens files of up to 50 MB on such a drive. To raise the limit to 4 GB,
run these as administrator:
  reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v FileSizeLimitInBytes /t REG_DWORD /d 0xffffffff /f
  net stop webclient
  net start webclient
Windows shows the free space of drive C: for it, as WebDAV names none.
`

// driveTargetCheck returns the drive as X:.
func driveTargetCheck(at string) (string, error) {
	letter := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(at, `\`), ":"))
	if len(letter) != 1 || letter[0] < 'A' || letter[0] > 'Z' {
		return "", fmt.Errorf("%q is not a drive letter such as X:", at)
	}
	return letter + ":", nil
}

// driveWindowCheck warns in an administrator window. Windows keeps the drives of the
// administrator token and of the normal one apart, and Explorer runs with the normal one.
func driveWindowCheck() {
	token := windows.GetCurrentProcessToken()
	if !token.IsElevated() {
		return
	}
	normal, err := token.GetLinkedToken()
	if err != nil {
		return // no second token, so Explorer sees the same drives
	}
	_ = normal.Close()                                                                                                                                        //nolint:errcheck,gosec
	cmdutil.Eprintf("ptyfs: this window runs as administrator, so Explorer does not show the drive. Run the command in a normal terminal to see it there.\n") //nolint:errcheck
}

// driveLabelKeys is where Explorer keeps the name of the network drive at address.
// It writes the address with or without DavWWWRoot.
func driveLabelKeys(address string) ([]string, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	const mounts = `Software\Microsoft\Windows\CurrentVersion\Explorer\MountPoints2\`
	host := mounts + "##" + u.Hostname() + "@" + u.Port()
	path := strings.ReplaceAll(strings.TrimSuffix(u.Path, "/"), "/", "#")
	return []string{host + path, host + "#DavWWWRoot" + path}, nil
}

// driveLabelSet makes Explorer show label instead of the address and its secret.
// The drive works without it, so a failure is not reported.
func driveLabelSet(address, label string) (remove func()) {
	paths, err := driveLabelKeys(address)
	if err != nil {
		return func() {}
	}
	for _, path := range paths {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			continue
		}
		_ = key.SetStringValue("_LabelFromReg", label) //nolint:errcheck,gosec
		_ = key.Close()                                //nolint:errcheck,gosec
	}
	return func() {
		for _, path := range paths {
			_ = registry.DeleteKey(registry.CURRENT_USER, path) //nolint:errcheck,gosec
		}
	}
}

func driveAttach(ctx context.Context, address, at string, _ bool) error {
	err := driveCommand(ctx, "net", "use", at, address, "/persistent:no")
	// Error 67 is what net use reports while the WebClient service is stopped.
	if err != nil && strings.Contains(err.Error(), " 67 ") {
		return fmt.Errorf("%w (Windows needs its WebClient service for this. Start it as administrator with: net start webclient. On Windows Server first run: Install-WindowsFeature WebDAV-Redirector, and restart)", err)
	}
	return err
}

func driveDetach(at string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return driveCommand(ctx, "net", "use", at, "/delete", "/yes")
}
