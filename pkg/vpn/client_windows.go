//go:build windows

// Package vpn pkg/vpn/client_windows.go c3-app-vpn
package vpn

import (
	"errors"

	"golang.org/x/sys/windows"
)

var errRightsMissing = errors.New("the VPN client needs administrator rights on Windows, for its network adapter and routes. " +
	"It works in the service of the computer. Run as administrator: skywire service start")

// clientRightsCheck fails before anything is changed when the visor has too few rights.
func clientRightsCheck() error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return nil
	}
	return errRightsMissing
}
