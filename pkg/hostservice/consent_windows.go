//go:build windows && !tinygo

// Package hostservice pkg/hostservice/consent_windows.go c2-vis-service
package hostservice

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// ConsentService is the service that the tray icon of the current user controls. That is the
// one in use, or that of the computer when none is.
func ConsentService() (Service, Status, error) {
	for _, service := range []Service{{}, {User: true}} {
		if status, err := service.Status(); err == nil && (status.Running || status.Boot) {
			return service, status, nil
		}
	}
	status, err := Service{}.Status()
	return Service{}, status, err
}

// StartWithConsent starts the service. Windows asks the user first when that needs
// administrator rights.
func (s Service) StartWithConsent() error { return s.consent("start", s.Start) }

// StopWithConsent stops the service, with the question of StartWithConsent.
func (s Service) StopWithConsent() error { return s.consent("stop", s.Stop) }

// BootSetWithConsent is Enable or Disable, with the question of StartWithConsent.
func (s Service) BootSetWithConsent(on bool) error {
	if on {
		return s.consent("enable", s.Enable)
	}
	return s.consent("disable", s.Disable)
}

func (s Service) consent(verb string, change func() error) error {
	err := change()
	if _, denied := errors.AsType[ErrRights](err); !denied {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var texts [3]*uint16
	for i, text := range []string{"runas", exe, "service " + verb} {
		if texts[i], err = windows.UTF16PtrFromString(text); err != nil {
			return err
		}
	}
	return windows.ShellExecute(0, texts[0], texts[1], texts[2], nil, windows.SW_HIDE)
}
