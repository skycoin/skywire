//go:build !windows && !(js && wasm)

// Package pty pkg/pty/pty_unix.go c3-vis-pty
package pty

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/creack/pty"
)

// Pty errors.
var (
	ErrPtyAlreadyRunning = errors.New("a pty session is already running")
	ErrPtyNotRunning     = errors.New("no active pty session")
)

// Pty runs a local pty.
type Pty struct {
	pty *os.File
	cmd *exec.Cmd
	mx  sync.RWMutex
	// runAs, when set, is the user the shell runs as.
	runAs *runAs
	// shellSignals, for a ShellInProcess session, carries its typed signals.
	shellSignals chan os.Signal
}

// NewPty creates a new Pty.
func NewPty() *Pty {
	return new(Pty)
}

// Stop stops the running command and closes the pty.
func (s *Pty) Stop() error {
	s.mx.Lock()
	defer s.mx.Unlock()

	if s.pty == nil {
		return ErrPtyNotRunning
	}

	err := s.pty.Close()
	s.pty = nil
	if s.shellSignals != nil {
		// a command the in-process shell runs ends as on Ctrl+C, then the shell on the hangup
		shellSignalOffer(s.shellSignals, os.Interrupt)
		s.shellSignals = nil
	}
	// Reap the child process to avoid zombies.
	if s.cmd != nil {
		// Force-terminate the shell's process GROUP before waiting. Closing the
		// master alone relies on the foreground app exiting on SIGHUP/EOF, which
		// a program like cat / vim / top may not do — leaving cmd.Wait to block
		// forever. That matters for the persistent-session GC, which reaps
		// detached sessions whose shells may sit in such a program. The shell is
		// a session/group leader (creack/pty sets Setsid, so pgid == pid), so
		// the negative pid targets the whole group. Best-effort — an
		// already-exited process just yields ESRCH.
		if p := s.cmd.Process; p != nil && p.Pid > 0 {
			_ = syscall.Kill(-p.Pid, syscall.SIGKILL) //nolint:errcheck
		}
		_ = s.cmd.Wait() //nolint:errcheck
		s.cmd = nil
	}
	return err
}

// Read reads any stdout or stderr outputs from the pty.
//
// The lock is held only to capture the *os.File, NOT across the blocking read:
// the read can block indefinitely (waiting for shell output), and holding the
// RLock that whole time would deadlock Stop, which needs the write lock to close
// the fd. Capturing then reading outside the lock lets Stop close the fd, which
// unblocks this read with an error. Safe against fd reuse because os.File.Read
// returns ErrClosed (without touching the raw fd) once the file is closed.
func (s *Pty) Read(b []byte) (int, error) {
	s.mx.RLock()
	f := s.pty
	s.mx.RUnlock()

	if f == nil {
		return 0, ErrPtyNotRunning
	}

	return f.Read(b)
}

// Write writes to the stdin of the pty. Like Read, it captures the *os.File
// under the lock and writes outside it — a write can block when the pty buffer
// is full, and holding the lock would deadlock Stop.
func (s *Pty) Write(b []byte) (int, error) {
	s.mx.RLock()
	f, sig := s.pty, s.shellSignals
	s.mx.RUnlock()

	if f == nil {
		return 0, ErrPtyNotRunning
	}
	if sig != nil {
		shellSignalSend(f, b, sig)
	}

	return f.Write(b)
}

// Start runs a command with the given command name, args, optional window size, and optional environment variables.
// If env is provided, those variables will be merged with (and override) the host's environment.
func (s *Pty) Start(name string, args []string, size *WinSize, env []string) error {
	s.mx.Lock()
	defer s.mx.Unlock()

	if s.pty != nil {
		return ErrPtyAlreadyRunning
	}
	if started, err := s.shellInProcessStart(name, args, size, env); started {
		return err
	}

	path := commandNameResolve(name)
	if s.runAs != nil && name == DefaultCmd && s.runAs.shell != "" {
		path = s.runAs.shell
	}
	cmd := exec.Command(path, args...) //nolint:gosec
	if name == DefaultCmd && len(args) == 0 {
		// A leading dash starts it as a login shell, which reads the user's profile.
		cmd.Args[0] = "-" + filepath.Base(path)
	}
	cmd.Env = mergeEnv(s.runAs.envBase(os.Environ()), env)
	s.runAs.apply(cmd)
	var sz *pty.Winsize
	var err error

	if size == nil {
		sz = nil
	} else {
		sz = size.PtySize()
	}

	f, err := ptyStartAs(cmd, sz, s.runAs)
	if err != nil {
		return err
	}

	s.pty = f
	s.cmd = cmd
	return nil
}

// mergeEnv merges the base environment with override variables.
// Variables in override will replace any matching variables in base.
func mergeEnv(base, override []string) []string {
	if len(override) == 0 {
		return base
	}

	// Build a map of override variables for quick lookup
	overrideMap := make(map[string]string)
	for _, e := range override {
		if idx := strings.Index(e, "="); idx > 0 {
			overrideMap[e[:idx]] = e
		}
	}

	// Filter base, keeping only variables not in override
	result := make([]string, 0, len(base)+len(override))
	for _, e := range base {
		if idx := strings.Index(e, "="); idx > 0 {
			key := e[:idx]
			if _, exists := overrideMap[key]; !exists {
				result = append(result, e)
			}
		}
	}

	// Add all override variables
	result = append(result, override...)

	return result
}

// SetPtySize sets the pty size.
func (s *Pty) SetPtySize(size *WinSize) error {
	s.mx.RLock()
	defer s.mx.RUnlock()

	if s.pty == nil {
		return ErrPtyNotRunning
	}

	sz := size.PtySize()

	return pty.Setsize(s.pty, sz)
}

// commandNameResolve is name, or when a client asks for the default /bin/bash,
// the host user's own shell, falling back to a shell the host has (Android
// has no /bin/bash).
func commandNameResolve(name string) string {
	if name != DefaultCmd {
		return name
	}
	for _, shell := range []string{passwdShell(), DefaultCmd, os.Getenv("SHELL"), "/bin/sh", "/system/bin/sh"} {
		if shell == "" {
			continue
		}
		if _, err := os.Stat(shell); err == nil { //nolint:gosec // a fixed list of shell paths
			return shell
		}
	}
	return name
}

// passwdShell is the login shell /etc/passwd gives the user running this
// process, or "" where there is none.
func passwdShell() string {
	return passwdShellOf(strconv.Itoa(os.Getuid()))
}

// passwdShellOf is the login shell /etc/passwd gives uid, or "".
func passwdShellOf(uid string) string {
	passwd, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(passwd), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) == 7 && fields[2] == uid {
			return fields[6]
		}
	}
	return ""
}

// shellSignalOffer sends s unless one is already waiting.
func shellSignalOffer(sig chan os.Signal, s os.Signal) {
	select {
	case sig <- s:
	default:
	}
}

// runAsSet makes the next Start run as r.
func (s *Pty) runAsSet(r *runAs) {
	s.mx.Lock()
	s.runAs = r
	s.mx.Unlock()
}

// ptyStartAs starts cmd on a new pty like pty.StartWithSize. When r is set
// it first gives r the terminal device, as sshd does, so tools that open
// it by name work for that user.
func ptyStartAs(cmd *exec.Cmd, sz *pty.Winsize, r *runAs) (*os.File, error) {
	if r == nil {
		return pty.StartWithSize(cmd, sz) //nolint:gosec
	}
	ptmx, tty, err := pty.Open()
	if err != nil {
		return nil, err
	}
	defer tty.Close() //nolint:errcheck
	if err := os.Chown(tty.Name(), int(r.uid), int(r.gid)); err != nil {
		_ = ptmx.Close() //nolint:errcheck
		return nil, err
	}
	if sz != nil {
		if err := pty.Setsize(ptmx, sz); err != nil {
			_ = ptmx.Close() //nolint:errcheck
			return nil, err
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	if err := cmd.Start(); err != nil {
		_ = ptmx.Close() //nolint:errcheck
		return nil, err
	}
	return ptmx, nil
}
