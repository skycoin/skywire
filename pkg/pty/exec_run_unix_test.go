//go:build !windows && !(js && wasm)

// Package pty pkg/pty/exec_run_unix_test.go c3-vis-pty
package pty

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The time limit must end what the command left behind, not only the command.
func TestExecTimeoutKillsChildren(t *testing.T) {
	for name, script := range map[string]string{
		"command still running":  "sleep 60 & echo $!; wait",
		"command already exited": "sleep 60 & echo $!",
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			var resp CommandExecResult
			require.NoError(t, (&LocalPtyGateway{}).Exec(&CommandExecReq{Name: "sh", Arg: []string{"-c", script}, TimeoutMS: 500}, &resp))
			require.Less(t, time.Since(start), 10*time.Second)
			require.True(t, resp.TimedOut)
			pid, err := strconv.Atoi(strings.TrimSpace(string(resp.Stdout)))
			require.NoError(t, err)
			require.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, 5*time.Second, 20*time.Millisecond, "the child still runs")
		})
	}
}

// A process outside the group keeps running, but does not hold the call.
func TestExecRunOutputHeldOutsideGroup(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("no setsid here")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "setsid sleep 8 & echo out") //nolint:gosec
	cmd.SysProcAttr = execSysProcAttr()
	var out, errOut bytes.Buffer
	start := time.Now()
	require.NoError(t, execRun(ctx, cmd, &out, &errOut))
	require.Less(t, time.Since(start), 6*time.Second)
	require.Equal(t, "out\n", out.String())
}

// Without a time limit reached, late output of a background job still arrives.
func TestExecRunKeepsLateOutput(t *testing.T) {
	cmd := exec.CommandContext(context.Background(), "sh", "-c", "(sleep 0.3; echo late) & echo early; echo oops >&2; exit 3")
	var out, errOut bytes.Buffer
	err := execRun(context.Background(), cmd, &out, &errOut)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, 3, exitErr.ExitCode())
	require.Equal(t, "early\nlate\n", out.String())
	require.Equal(t, "oops\n", errOut.String())
}
