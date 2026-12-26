// Package pty pkg/pty/exec_gateway.go c3-vis-pty
// One-shot exec without a PTY, gated by the same whitelist as Start. Output is capped at
// execMaxOutputBytes and the process is killed at the timeout (default 30s).

package pty

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

// execMaxOutputBytes caps stdout and stderr each, enough for config and log reads but not
// for streaming.
const execMaxOutputBytes = 16 * 1024 * 1024

// execMaxStdinBytes caps stdin, which travels over dmsg. Large input should use Start
// instead.
const execMaxStdinBytes = 1 * 1024 * 1024

// execDefaultTimeout applies when the caller gives none. It allows a slow journalctl dump
// but kills a misused `tail -f`.
const execDefaultTimeout = 30 * time.Second

// execMaxTimeout bounds caller timeouts so a buggy caller cannot hold the host indefinitely.
const execMaxTimeout = 5 * time.Minute

// CommandExecReq is the input to PtyGateway.Exec. Mirrors CommandReq
// for the interactive Start path but adds Stdin and TimeoutMS.
type CommandExecReq struct {
	Name      string   // command, looked up in $PATH on the host
	Arg       []string // command arguments
	Env       []string // additional env vars; merged on top of host env
	Stdin     []byte   // optional stdin; capped at execMaxStdinBytes
	TimeoutMS int64    // wall-clock cap; 0 = execDefaultTimeout
}

// CommandExecResult is the output of PtyGateway.Exec. Output past execMaxOutputBytes is
// truncated and flagged, and ExitCode is -1 on signal kill as in os/exec.
type CommandExecResult struct {
	Stdout          []byte
	Stderr          []byte
	StdoutTruncated bool
	StderrTruncated bool
	ExitCode        int
	TimedOut        bool
	// DurationMS is the time from spawn to exit or timeout.
	DurationMS int64
}

// Exec runs Name and Arg without a PTY, all within one call. It does not touch gateway
// state, so it is safe to run concurrently with other Exec calls and a Start session.
func (g *LocalPtyGateway) Exec(req *CommandExecReq, resp *CommandExecResult) error {
	if req == nil || req.Name == "" {
		return errors.New("dmsgpty: Exec: empty command name")
	}
	if len(req.Stdin) > execMaxStdinBytes {
		return fmt.Errorf("dmsgpty: Exec: stdin %d > max %d", len(req.Stdin), execMaxStdinBytes)
	}

	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = execDefaultTimeout
	}
	if timeout > execMaxTimeout {
		timeout = execMaxTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	start := time.Now()
	{
		var stdoutBuf, stderrBuf capBuffer
		stdoutBuf.cap = execMaxOutputBytes
		stderrBuf.cap = execMaxOutputBytes
		if code, ok := execBuiltin(ctx, req, &stdoutBuf, &stderrBuf); ok {
			resp.Stdout, resp.Stderr = stdoutBuf.bytes(), stderrBuf.bytes()
			resp.StdoutTruncated, resp.StderrTruncated = stdoutBuf.truncated, stderrBuf.truncated
			resp.DurationMS = time.Since(start).Milliseconds()
			resp.TimedOut = ctx.Err() == context.DeadlineExceeded
			resp.ExitCode = code
			return nil
		}
	}
	cmd := exec.CommandContext(ctx, req.Name, req.Arg...) //nolint:gosec // intentional remote exec; gated by dmsgpty whitelist
	cmd.Env = mergeEnv(g.runAs.envBase(envSnapshotForExec()), req.Env)
	// Setsid so a hung child doesn't take the parent visor with it
	// — SIGKILL on context timeout reaches the whole process group.
	cmd.SysProcAttr = execSysProcAttr()
	g.runAs.apply(cmd)

	if len(req.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(req.Stdin)
	}

	var stdoutBuf, stderrBuf capBuffer
	stdoutBuf.cap = execMaxOutputBytes
	stderrBuf.cap = execMaxOutputBytes
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err := cmd.Run()

	resp.Stdout = stdoutBuf.bytes()
	resp.Stderr = stderrBuf.bytes()
	resp.StdoutTruncated = stdoutBuf.truncated
	resp.StderrTruncated = stderrBuf.truncated
	resp.DurationMS = time.Since(start).Milliseconds()

	if ctx.Err() == context.DeadlineExceeded {
		resp.TimedOut = true
		// Return without err for timeout — caller looks at TimedOut.
		// ExitCode will be -1 (signal-killed) on Unix.
		resp.ExitCode = -1
		return nil
	}
	if err == nil {
		resp.ExitCode = 0
		return nil
	}
	// exec.ExitError gives a real exit code; other errors leave -1.
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		resp.ExitCode = ee.ExitCode()
		return nil
	}
	// The command never ran (not found, or no processes on this platform).
	// Say so, or the caller sees an empty result and no reason.
	resp.Stderr = append(resp.Stderr, fmt.Sprintf("dmsgpty: exec %s: %v\n", req.Name, err)...)
	resp.ExitCode = -1
	return nil
}

// Exec on the proxied gateway forwards to the underlying PtyClient.
// Same one-shot semantics; the proxy adds nothing but the RPC hop.
func (g *ProxiedPtyGateway) Exec(req *CommandExecReq, resp *CommandExecResult) error {
	return g.ptyC.execCall(req, resp)
}

// capBuffer buffers up to cap bytes, then drops writes and sets truncated. Each stream has
// its own, so the mutex mx is only defensive.
type capBuffer struct {
	mx        sync.Mutex
	buf       bytes.Buffer
	cap       int
	truncated bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	c.mx.Lock()
	defer c.mx.Unlock()
	room := c.cap - c.buf.Len()
	if room <= 0 {
		c.truncated = true
		// Pretend we wrote everything so the producer doesn't error.
		// The truncated flag carries the real signal upstream.
		return len(p), nil
	}
	if len(p) <= room {
		return c.buf.Write(p)
	}
	c.truncated = true
	n, err := c.buf.Write(p[:room])
	// Drop the rest.
	return n + (len(p) - room), err
}

func (c *capBuffer) bytes() []byte {
	c.mx.Lock()
	defer c.mx.Unlock()
	out := make([]byte, c.buf.Len())
	copy(out, c.buf.Bytes())
	return out
}

// envSnapshotForExec returns the host environment used as the exec base. Tests can stub it.
var envSnapshotForExec = func() []string {
	return defaultEnvSnapshot()
}

// execSysProcAttr, per platform in the exec_*.go files, sets up commands so that context
// cancel reaches the whole process group. It is a no-op on Windows.

// _ catches misspell linter on this file when it would otherwise
// pass without exercise.
var _ = io.EOF
