//go:build !js

package commands

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/logging"
)

const appTestProgram = `package main

import "sys/net"

func main() {
	var tick i32
	var ready i32
	for true {
		printf("tick %d\n", tick)
		tick++
		ready = net.Update(20)
	}
}
`

// TestAppRunLifecycle runs a looping CX program as a launcher app, the way
// `visor app add <name> cx` does, through start, log, restart, stop and rm.
func TestAppRunLifecycle(t *testing.T) {
	AppRegister()
	dir := t.TempDir()
	program := filepath.Join(dir, "tick.cx")
	require.NoError(t, os.WriteFile(program, []byte(appTestProgram), 0o600))

	procM, err := appserver.NewProcManager(nil, nil, nil, nil, ":0", "")
	require.NoError(t, err)
	defer procM.Close() //nolint:errcheck

	ac := appserver.AppConfig{Name: "tick", Binary: AppName, Args: []string{"--enable=net", "--executor=vm", program}, Port: 77}
	conf := launcher.AppLauncherConfig{
		Apps:       []appserver.AppConfig{ac},
		ServerAddr: ":0",
		BinPath:    filepath.Join(dir, "bin"),
		LocalPath:  filepath.Join(dir, "local"),
	}
	l, err := launcher.NewLauncher(logging.MustGetLogger("cx_app_test"), conf, nil, nil, procM)
	require.NoError(t, err)

	logsHaveTick := func(after time.Time) bool {
		proc, ok := procM.ProcByName("tick")
		if !ok {
			return false
		}
		lines, err := proc.Logs().LogsSince(after)
		return err == nil && strings.Contains(strings.Join(lines, "\n"), "tick 1")
	}
	running := func() bool {
		state, ok := l.AppState("tick")
		return ok && state.Status == appserver.AppStatusRunning
	}

	start := time.Now()
	require.NoError(t, l.StartApp("tick", nil, nil))
	require.Eventually(t, running, 10*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool { return logsHaveTick(start) }, 10*time.Second, 20*time.Millisecond, "program output never reached the app log")

	restart := time.Now()
	require.NoError(t, l.RestartApp("tick", "tick"))
	require.Eventually(t, func() bool { return logsHaveTick(restart) }, 10*time.Second, 20*time.Millisecond, "no output after restart")

	stopped, err := l.StopApp("tick")
	require.NoError(t, err)
	require.NotNil(t, stopped)
	require.Eventually(t, func() bool {
		proc, ok := procM.ProcByName("tick")
		return !ok && proc == nil
	}, 5*time.Second, 20*time.Millisecond, "the stop context did not end the program")
	state, ok := l.AppState("tick")
	require.True(t, ok)
	require.Equal(t, appserver.AppStatusStopped, state.Status, state.DetailedStatus)
	stacks := make([]byte, 1<<20)
	require.Eventually(t, func() bool {
		return !strings.Contains(string(stacks[:runtime.Stack(stacks, true)]), "skycoin-cx")
	}, 5*time.Second, 20*time.Millisecond, "a goroutine of the CX run is left after stop")

	conf.Apps = nil
	l.ResetConfig(conf)
	require.ErrorIs(t, l.StartApp("tick", nil, nil), launcher.ErrAppNotFound)
}
