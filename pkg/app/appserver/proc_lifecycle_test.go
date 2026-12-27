// Package appserver tests the external-process Start/Stop lifecycle and the RPC gateway
// setters.
package appserver

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

func TestProcManager_StartExternalThenStop(t *testing.T) {
	// Skip on Windows, where Stop waits for an IPC dial-back that a generic binary never
	// makes, and /bin/sleep does not exist.
	if runtime.GOOS == "windows" {
		t.Skip("external-process SIGINT lifecycle is POSIX-only; Windows uses IPC shutdown")
	}

	m := newManager(t)
	defer func() { _ = m.Close() }() //nolint

	conf := appcommon.ProcConfig{
		AppName:   "sleeper",
		ProcKey:   appcommon.RandProcKey(),
		BinaryLoc: "/bin/sleep",
		ProcArgs:  []string{"30"},
	}

	pid, err := m.Start(conf)
	require.NoError(t, err)
	require.NotZero(t, pid)

	// Starting the same app again must be rejected.
	_, err = m.Start(conf)
	require.ErrorIs(t, err, ErrAppAlreadyStarted)

	// Stop signals the process and pops it from the registry.
	require.NoError(t, m.Stop("sleeper"))

	_, err = m.Stats("sleeper")
	require.ErrorIs(t, err, ErrNoSuchApp)
}

func TestProcManager_StartBadBinary(t *testing.T) {
	m := newManager(t)
	defer func() { _ = m.Close() }() //nolint

	conf := appcommon.ProcConfig{
		AppName:   "broken",
		ProcKey:   appcommon.RandProcKey(),
		BinaryLoc: "/nonexistent/binary/path",
	}

	_, err := m.Start(conf)
	require.Error(t, err) // exec.Start fails; proc is rolled back

	_, ok := m.ProcByName("broken") //nolint
	require.False(t, ok)
}

func TestRPCGateway_Setters(t *testing.T) {
	p := &Proc{log: logging.MustGetLogger("proc-test")}
	gw := NewRPCGateway(logging.MustGetLogger("gw-test"), p)

	require.NoError(t, gw.SetConnectionDuration(123, nil))
	require.Equal(t, int64(123), p.ConnectionDuration())

	appErr := "boom"
	require.NoError(t, gw.SetError(&appErr, nil))
	require.Equal(t, "boom", p.Error())

	require.NoError(t, gw.SetAppPort(routing.Port(42), nil))
	require.Equal(t, routing.Port(42), p.GetAppPort())
}

// The end of an old run comes after a restart has put a new run under the
// same name. It must leave the new run and its error alone.
func TestProcManager_OldRunEndKeepsNewRun(t *testing.T) {
	m := newManager(t)
	defer func() { _ = m.Close() }() //nolint

	oldRun := &Proc{appName: "app", m: m, err: "old error"}
	newRun := &Proc{appName: "app", m: m}
	m.procs["app"] = newRun

	oldRun.ended()
	require.ErrorIs(t, m.popProc("app", oldRun), ErrNoSuchApp)

	current, ok := m.ProcByName("app")
	require.True(t, ok)
	require.Same(t, newRun, current)
	_, ok = m.ErrorByName("app")
	require.False(t, ok)

	newRun.SetError("new error")
	newRun.ended()
	_, ok = m.ProcByName("app") //nolint
	require.False(t, ok)
	appErr, ok := m.ErrorByName("app")
	require.True(t, ok)
	require.Equal(t, "new error", appErr)
}
