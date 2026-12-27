//go:build windows

// Package appserver pkg/app/appserver/proc_credential_windows.go c2-vis-appsvc
//
// POSIX setuid does not translate to Windows, so the app launcher cannot run apps as
// another user there.
package appserver

import (
	"fmt"
	"os/exec"
)

// applyProcCredentials returns an error on Windows if User or Group is set, so it does
// not silently run as the wrong user.
func applyProcCredentials(_ *exec.Cmd, username, _ string) error {
	if username == "" {
		return nil
	}
	return fmt.Errorf("AppConfig.User is not supported on Windows; remove the field or run on a POSIX host")
}
