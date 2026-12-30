//go:build !windows || tinygo

// Package hostservice pkg/hostservice/consent_other.go c2-vis-service
package hostservice

// ConsentService fails, as only the tray icon of Windows controls the service.
func ConsentService() (Service, Status, error) { return Service{}, Status{}, ErrUnsupported }

// StartWithConsent is only on Windows.
func (s Service) StartWithConsent() error { return ErrUnsupported }

// StopWithConsent is only on Windows.
func (s Service) StopWithConsent() error { return ErrUnsupported }

// BootSetWithConsent is only on Windows.
func (s Service) BootSetWithConsent(bool) error { return ErrUnsupported }
