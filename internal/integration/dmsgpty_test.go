//go:build !no_ci

// End-to-end test of dmsgpty remote exec and its whitelist. visor-b is the hypervisor of
// visor-a and visor-c. All three e2e configs need pty.allow_rpc_exec or exec fails.
package integration_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// VisorPtyExec runs `cli pty exec` on remotePK from callerVisor. err is only set on a
// docker-exec failure, and command tokens must have no spaces.
func (env *TestEnv) VisorPtyExec(callerVisor, remotePK string, cmdAndArgs ...string) (ExecResult, error) {
	full := fmt.Sprintf("/release/skywire cli --rpc %s:3435 pty exec %s -- %s",
		callerVisor, remotePK, strings.Join(cmdAndArgs, " "))
	return env.execResult(full)
}

// retryPtyExec polls until want accepts the result. It logs every attempt, because
// require.Eventually evaluates its message args at call time and prints a zero result.
func retryPtyExec(t *testing.T, timeout, interval time.Duration,
	exec func() (ExecResult, error), want func(ExecResult, error) bool) (ExecResult, bool) {
	t.Helper()

	var res ExecResult
	var err error
	deadline := time.Now().Add(timeout)
	for attempt := 1; ; attempt++ {
		res, err = exec()
		if want(res, err) {
			return res, true
		}
		t.Logf("pty exec attempt %d: err=%v exit=%d stdout=%q stderr=%q",
			attempt, err, res.ExitCode, strings.TrimSpace(res.Stdout()), strings.TrimSpace(res.Stderr()))
		if time.Now().After(deadline) {
			return res, false
		}
		time.Sleep(interval)
	}
}

// TestEnv_DmsgPtyExec runs /bin/hostname on visor-a and visor-c from visor-b, then
// checks that a non-whitelisted caller is rejected.
func TestEnv_DmsgPtyExec(t *testing.T) {
	start := time.Now()
	env := NewEnv().
		GatherContainersInfo().
		GatherVisorPKs([]string{visorA, visorB, visorC})

	// dmsgpty rides the dmsg overlay, so the peers just need live dmsg sessions.
	for _, visor := range []string{visorA, visorB, visorC} {
		err := env.WaitForDmsgDiscoveryEntry(visor, 120*time.Second)
		if err != nil {
			t.Logf("Failed to find DMSG discovery entry for %s: %v", visor, err)
			if logs, logErr := env.ReadLog(visor); logErr == nil {
				t.Logf("Logs for %s:\n%s", visor, logs)
			}
		}
		require.NoError(t, err, "Visor %s not found in DMSG discovery", visor)
	}

	pkC := env.visorPKs[visorC]

	// The output must be the remote's hostname, which proves it did not run on visor-b.
	// Retry, as the first DialStream to a peer can return a transient dmsg-202.
	for _, remote := range []string{visorA, visorC} {
		pk := env.visorPKs[remote]
		res, ok := retryPtyExec(t, 60*time.Second, 3*time.Second, func() (ExecResult, error) {
			return env.VisorPtyExec(visorB, pk, "/bin/hostname")
		}, func(res ExecResult, err error) bool {
			return err == nil && res.ExitCode == 0 && strings.TrimSpace(res.Stdout()) == remote
		})
		require.True(t, ok, "dmsgpty exec visor-b->%s did not return the remote hostname", remote)
		t.Logf("dmsgpty exec visor-b->%s: hostname=%q exit=%d", remote, strings.TrimSpace(res.Stdout()), res.ExitCode)
	}

	// visor-a is not on visor-c's pty whitelist, so visor-c must reject it. Retry past
	// cold-session errors until the rejection appears.
	neg, ok := retryPtyExec(t, 60*time.Second, 3*time.Second, func() (ExecResult, error) {
		return env.VisorPtyExec(visorA, pkC, "/bin/hostname")
	}, func(res ExecResult, err error) bool {
		return err == nil && res.ExitCode != 0 && strings.Contains(res.Combined(), "reject")
	})
	require.True(t, ok, "expected non-whitelisted pty exec visor-a->visor-c to be rejected")
	t.Logf("dmsgpty whitelist gate held: visor-a->visor-c rejected (exit=%d)", neg.ExitCode)

	t.Logf("TestEnv_DmsgPtyExec completed in %v", time.Since(start).Round(time.Second))
}
