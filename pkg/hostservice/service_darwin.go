//go:build darwin

// Package hostservice pkg/hostservice/service_darwin.go c2-vis-service
package hostservice

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	rightsText = "this needs root. Run: sudo %s"

	launchdLabel  = "com.skycoin.skywire"
	launchdPlist  = "/Library/LaunchDaemons/" + launchdLabel + ".plist" // of the macOS package
	stopWait      = 45 * time.Second
	stopWaitEvery = 200 * time.Millisecond
)

func (s Service) domain() string {
	if s.User {
		return "gui/" + strconv.Itoa(os.Getuid())
	}
	return "system"
}

func (s Service) target() string { return s.domain() + "/" + launchdLabel }

func (s Service) plist() (string, error) {
	if !s.User {
		return launchdPlist, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), err
}

func launchctl(args ...string) (string, error) {
	out, err := exec.Command("launchctl", args...).CombinedOutput() //nolint:gosec
	if err != nil {
		return "", fmt.Errorf("launchctl %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// prepare checks the rights and returns the plist, which it writes for the current user.
func (s Service) prepare(verb string) (string, error) {
	if !s.User && os.Geteuid() != 0 {
		return "", ErrRights{s.command(verb)}
	}
	path, err := s.plist()
	if err != nil {
		return "", err
	}
	if s.User {
		return path, userPlistWrite(path)
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return "", ErrNotInstalled
	}
	return path, nil
}

// userPlistWrite writes the agent of the current user, which like the daemon of the
// package is off until it is enabled.
func userPlistWrite(path string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var program strings.Builder
	if err := xml.EscapeText(&program, []byte(exe)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec
		return err
	}
	return os.WriteFile(path, []byte(fmt.Sprintf(userPlist, launchdLabel, program.String())), 0o644) //nolint:gosec
}

const userPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>Disabled</key>
	<true/>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>service</string>
		<string>run</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>20</integer>
	<key>ExitTimeOut</key>
	<integer>40</integer>
</dict>
</plist>
`

func (s Service) loaded() bool {
	_, err := launchctl("print", s.target())
	return err == nil
}

// Start starts the service now. launchd loads no disabled service, so one that is off at
// boot is enabled only while it is loaded.
func (s Service) Start() error {
	plist, err := s.prepare("start")
	if err != nil || s.loaded() {
		return err
	}
	boot, err := s.boot()
	if err != nil {
		return err
	}
	if !boot {
		if _, err := launchctl("enable", s.target()); err != nil {
			return err
		}
	}
	_, err = launchctl("bootstrap", s.domain(), plist)
	if !boot {
		_, disableErr := launchctl("disable", s.target())
		err = errors.Join(err, disableErr)
	}
	return err
}

// Stop stops the service now, by unloading it. launchd starts a loaded one again.
func (s Service) Stop() error {
	if _, err := s.prepare("stop"); err != nil || !s.loaded() {
		return err
	}
	if _, err := launchctl("bootout", s.target()); err != nil && s.loaded() {
		return err
	}
	for end := time.Now().Add(stopWait); s.loaded(); time.Sleep(stopWaitEvery) {
		if time.Now().After(end) {
			return fmt.Errorf("the service still runs after %s", stopWait)
		}
	}
	return nil
}

// Restart stops the service if it runs and starts it.
func (s Service) Restart() error {
	if _, err := s.prepare("restart"); err != nil {
		return err
	}
	return errors.Join(s.Stop(), s.Start())
}

// Enable makes the service start at boot, or at login for the current user.
func (s Service) Enable() error { return s.launchctlChange("enable") }

// Disable stops the service from starting at boot. It can still be started by hand.
func (s Service) Disable() error { return s.launchctlChange("disable") }

func (s Service) launchctlChange(verb string) error {
	if _, err := s.prepare(verb); err != nil {
		return err
	}
	_, err := launchctl(verb, s.target())
	return err
}

// boot reports whether launchd starts the service by itself. Both plists are off until an
// entry of launchctl enable.
func (s Service) boot() (bool, error) {
	out, err := launchctl("print-disabled", s.domain())
	if err != nil {
		return false, err
	}
	return bootParse(out), nil
}

func bootParse(out string) bool {
	for line := range strings.Lines(out) {
		if name, value, ok := strings.Cut(line, "=>"); ok && strings.TrimSpace(name) == `"`+launchdLabel+`"` {
			value = strings.TrimSpace(value)
			return value == "enabled" || value == "false"
		}
	}
	return false
}

// Status asks launchd about the service. It needs no rights.
func (s Service) Status() (Status, error) {
	plist, err := s.plist()
	if err != nil {
		return Status{}, err
	}
	if _, err := os.Stat(plist); errors.Is(err, fs.ErrNotExist) && !s.User {
		return Status{}, ErrNotInstalled
	}
	boot, err := s.boot()
	if err != nil {
		return Status{}, err
	}
	status := Status{Boot: boot, State: "stopped"}
	out, err := launchctl("print", s.target())
	if err != nil {
		return status, nil
	}
	status.State = stateParse(out)
	status.Running = status.State == "running"
	return status, nil
}

func stateParse(out string) string {
	for line := range strings.Lines(out) {
		if state, ok := strings.CutPrefix(strings.TrimSpace(line), "state = "); ok {
			return state
		}
	}
	return "loaded"
}
