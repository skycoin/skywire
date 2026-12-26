//go:build windows || (js && wasm)

// Package pty pkg/pty/run_as_other.go c3-vis-pty
package pty

import (
	"fmt"
	"os/exec"
	"os/user"
)

// runAs is the account a key's processes run as. This platform cannot
// switch users, so it is never set.
type runAs struct{}

// runAsResolve accepts only the visor's own user here.
func runAsResolve(name string) (*runAs, error) {
	if name == "" {
		return nil, nil
	}
	if current, err := user.Current(); err == nil && current.Username == name {
		return nil, nil
	}
	return nil, fmt.Errorf("this visor cannot run a key as user %q on this platform", name)
}

func (r *runAs) apply(*exec.Cmd) {}

func (r *runAs) envBase(env []string) []string { return env }

func (r *runAs) same(*runAs) bool { return true }
