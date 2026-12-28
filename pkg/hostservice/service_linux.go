//go:build linux && !android

// Package hostservice pkg/hostservice/service_linux.go c2-vis-service
package hostservice

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const rightsText = "this needs root. Run: sudo %s"

func (s Service) systemctl(args ...string) (string, error) {
	if s.User {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.Command("systemctl", args...).CombinedOutput() //nolint:gosec
	return strings.TrimSpace(string(out)), err
}

func (s Service) change(verb string) error {
	if !s.User && os.Geteuid() != 0 {
		return ErrRights{s.command(verb)}
	}
	if out, err := s.systemctl(verb, Name); err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", verb, err, out)
	}
	return nil
}

// Start starts the service now.
func (s Service) Start() error { return s.change("start") }

// Stop stops the service now.
func (s Service) Stop() error { return s.change("stop") }

// Restart stops the service if it runs and starts it.
func (s Service) Restart() error { return s.change("restart") }

// Enable makes the service start at boot.
func (s Service) Enable() error { return s.change("enable") }

// Disable stops the service from starting at boot. It can still be started by hand.
func (s Service) Disable() error { return s.change("disable") }

// Status asks systemd about the service.
func (s Service) Status() (Status, error) {
	out, err := s.systemctl("show", "--property=LoadState,ActiveState,UnitFileState", Name)
	if err != nil {
		return Status{}, fmt.Errorf("systemctl show: %w: %s", err, out)
	}
	return statusParse(out)
}

func statusParse(out string) (Status, error) {
	values := map[string]string{}
	for line := range strings.Lines(out) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		values[key] = value
	}
	switch values["LoadState"] {
	case "":
		return Status{}, errors.New("systemctl show gave no state")
	case "not-found":
		return Status{}, ErrNotInstalled
	}
	return Status{
		Running: values["ActiveState"] == "active",
		Boot:    values["UnitFileState"] == "enabled",
		State:   values["ActiveState"],
	}, nil
}
