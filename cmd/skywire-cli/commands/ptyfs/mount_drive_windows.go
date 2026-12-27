//go:build windows

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_drive_windows.go c4-vis-cli
package cliptyfs

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const driveTargetUse = "<drive>"

const driveNotes = `  skywire cli pty fs mount <pk> X:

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

func driveAttach(ctx context.Context, url, at string, _ bool) error {
	err := driveCommand(ctx, "net", "use", at, url, "/persistent:no")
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
