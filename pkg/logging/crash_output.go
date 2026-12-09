// Package logging pkg/logging/crash_output.go c0-com-log
package logging

import (
	"os"
	"runtime/debug"
	"sync"

	"golang.org/x/term"
)

var (
	crashOutputMu sync.Mutex
	// crashOutputPath is the file CrashOutputTo was last given.
	crashOutputPath string
	// crashOutputStderr is the process's own stderr while fd 2 is a pipe the
	// process reads itself (skywire sh --window), which a crash cannot drain.
	crashOutputStderr *os.File
)

// CrashOutputTo mirrors the traceback of an unrecovered panic or fatal error
// to f as well as stderr, with every goroutine's stack in it.
//
// The traceback level is raised to "all" first. A binary with file
// capabilities (the dev loop's setcap cap_net_admin) runs with AT_SECURE, and
// the Go runtime then forces GOTRACEBACK=none (runtime/security_unix.go
// secureEnv), so a crash printed only the panic line and the signal line.
// SetTraceback can only raise the level, so a GOTRACEBACK=crash or system the
// operator set still applies.
//
// While CrashOutputStderr holds a terminal, the terminal keeps the crash
// output and f takes it back when the terminal is released.
func CrashOutputTo(f *os.File) error {
	debug.SetTraceback("all")
	crashOutputMu.Lock()
	defer crashOutputMu.Unlock()
	crashOutputPath = f.Name()
	if crashOutputStderr != nil && crashOutputStderrTerminal() {
		return nil
	}
	return debug.SetCrashOutput(f, debug.CrashOptions{})
}

// CrashOutputStderr is told the process's own stderr when fd 2 becomes a pipe
// the process reads, and nil when fd 2 is restored. The runtime has one crash
// output besides fd 2, so it goes to that stderr when it is a terminal, where
// a person sees it, or when no crash file is set. Otherwise the file keeps it.
func CrashOutputStderr(stderr *os.File) error {
	debug.SetTraceback("all")
	crashOutputMu.Lock()
	defer crashOutputMu.Unlock()
	crashOutputStderr = stderr
	if stderr != nil && (crashOutputPath == "" || crashOutputStderrTerminal()) {
		return debug.SetCrashOutput(stderr, debug.CrashOptions{})
	}
	if crashOutputPath == "" {
		return debug.SetCrashOutput(nil, debug.CrashOptions{})
	}
	f, err := os.OpenFile(crashOutputPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644) //nolint:gosec // the path the visor chose
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // SetCrashOutput keeps its own copy
	return debug.SetCrashOutput(f, debug.CrashOptions{})
}

func crashOutputStderrTerminal() bool {
	return term.IsTerminal(int(crashOutputStderr.Fd())) //nolint:gosec // a file descriptor fits in int
}
