//go:build !windows || tinygo

// Package hostservice pkg/hostservice/run_other.go c2-vis-service
package hostservice

import "context"

// Started reports whether the Windows service manager started this process.
func Started() bool { return false }

// Prepare sets the folder and the log of a process the Windows service manager started.
func Prepare() error { return nil }

// Run calls run, and ends it when the Windows service manager asks for it.
func Run(_ string, run func(context.Context) error) error { return run(context.Background()) }
