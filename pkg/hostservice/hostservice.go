// Package hostservice pkg/hostservice/hostservice.go c2-vis-service
// Package hostservice starts and stops Skywire as a service of the operating system, and
// turns its start at boot on and off, with systemd or the Windows service manager.
package hostservice

import (
	"errors"
	"fmt"
)

// Name is the name of the service.
const Name = "skywire"

// Errors of every system.
var (
	ErrNotInstalled = errors.New("the Skywire service is not installed")
	ErrUnsupported  = errors.New("not available on this system")
)

// ErrRights tells which command to run with the rights it needs.
type ErrRights struct{ Command string }

func (e ErrRights) Error() string {
	return fmt.Sprintf(rightsText, e.Command)
}

// Status is what the service manager says about the service.
type Status struct {
	Running bool   `json:"running"`
	Boot    bool   `json:"boot"`  // starts with the computer, or at login for the user level
	State   string `json:"state"` // in the words of the service manager
}

// Service is the service of the whole computer, or of the current user.
type Service struct{ User bool }

// command is the Skywire command that does verb, for messages.
func (s Service) command(verb string) string {
	if s.User {
		return "skywire service " + verb + " --user"
	}
	return "skywire service " + verb
}
