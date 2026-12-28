//go:build android || !(linux || darwin || (windows && !tinygo))

// Package hostservice pkg/hostservice/service_other.go c2-vis-service
package hostservice

const rightsText = "this needs administrator rights. Run: %s"

// Start is not available here.
func (s Service) Start() error { return ErrUnsupported }

// Stop is not available here.
func (s Service) Stop() error { return ErrUnsupported }

// Restart is not available here.
func (s Service) Restart() error { return ErrUnsupported }

// Enable is not available here.
func (s Service) Enable() error { return ErrUnsupported }

// Disable is not available here.
func (s Service) Disable() error { return ErrUnsupported }

// Status is not available here.
func (s Service) Status() (Status, error) { return Status{}, ErrUnsupported }
