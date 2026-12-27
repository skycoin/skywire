//go:build !js

// Package launcher pkg/app/launcher/restart_test.go c2-vis-appsvc
package launcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/logging"
)

func newRestartLauncher(t *testing.T, name string, policy appcommon.RestartPolicy, run appcommon.AppFunc) *AppLauncher {
	t.Helper()
	t.Cleanup(appnet.ClearNetworkers)
	RegisterApp(name, run)
	dir := t.TempDir()
	procM, err := appserver.NewProcManager(nil, nil, nil, nil, ":0", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = procM.Close() }) //nolint:errcheck
	l, err := NewLauncher(logging.MustGetLogger("restart_test"), AppLauncherConfig{
		Apps:       []appserver.AppConfig{{Name: name, Port: 81, RestartPolicy: string(policy)}},
		ServerAddr: ":0",
		BinPath:    filepath.Join(dir, "bin"),
		LocalPath:  filepath.Join(dir, "local"),
	}, nil, nil, procM)
	require.NoError(t, err)
	return l
}

func TestRestartOnFailure(t *testing.T) {
	var runs atomic.Int32
	l := newRestartLauncher(t, "restart-on-failure", appcommon.RestartOnFailure, func(ctx context.Context, _ []string) error {
		_, _ = appcommon.ProcConfigFromEnv() //nolint:errcheck
		if runs.Add(1) == 1 {
			return errors.New("first run fails")
		}
		<-ctx.Done()
		return ctx.Err()
	})
	require.NoError(t, l.StartApp("restart-on-failure", nil, nil))
	require.Eventually(t, func() bool { return runs.Load() == 2 }, 10*time.Second, 20*time.Millisecond)

	_, err := l.StopApp("restart-on-failure") //nolint:errcheck
	require.NoError(t, err)
	time.Sleep(2 * restartBackoff)
	require.EqualValues(t, 2, runs.Load(), "a stopped app must stay stopped")
}

func TestRestartEndsWithStop(t *testing.T) {
	var runs atomic.Int32
	l := newRestartLauncher(t, "restart-stop", appcommon.RestartOnFailure, func(context.Context, []string) error {
		_, _ = appcommon.ProcConfigFromEnv() //nolint:errcheck
		runs.Add(1)
		return errors.New("always fails")
	})
	require.NoError(t, l.StartApp("restart-stop", nil, nil))
	require.Eventually(t, func() bool {
		_, err := l.StopApp("restart-stop") //nolint:errcheck
		return err == nil
	}, 5*time.Second, 5*time.Millisecond)
	stopped := runs.Load()
	time.Sleep(3 * restartBackoff)
	require.LessOrEqual(t, runs.Load(), stopped+1)
}

func TestRestartPauseGrows(t *testing.T) {
	l := &AppLauncher{}
	for _, want := range []time.Duration{restartBackoff, 2 * restartBackoff, 4 * restartBackoff} {
		got, _ := l.restartPlan("app", 0)
		require.Equal(t, want, got)
	}
	for range 10 {
		l.restartPlan("app", 0)
	}
	got, _ := l.restartPlan("app", 0)
	require.Equal(t, restartBackoffMax, got)
	got, pending := l.restartPlan("app", restartSettled)
	require.Equal(t, restartBackoff, got)
	require.True(t, l.restartCancel("app"))
	require.Error(t, pending.Err())
	require.False(t, l.restartCancel("app"))
}

// Only the process that the pid file means is killed, not one that got its pid later.
func TestKillHangingOnlySameProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	start := func() (*exec.Cmd, chan struct{}) {
		cmd := exec.Command("sleep", "60")
		require.NoError(t, cmd.Start())
		ended := make(chan struct{})
		go func() { defer close(ended); _ = cmd.Wait() }() //nolint:errcheck
		return cmd, ended
	}
	ours, oursEnded := start()
	other, otherEnded := start()
	defer func() { _ = other.Process.Kill() }() //nolint:errcheck

	l := newTestLauncher(t, &appserver.MockProcManager{})
	require.NoError(t, ensureDir(&l.conf.LocalPath))
	require.NoError(t, l.persistPID("our app", appcommon.ProcID(ours.Process.Pid)))
	pidPath := filepath.Join(l.conf.LocalPath, appsPIDFileName)
	f, err := os.OpenFile(pidPath, os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec
	require.NoError(t, err)
	_, err = fmt.Fprintf(f, "reused %d another-start\nold %d\n", other.Process.Pid, other.Process.Pid)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	require.NoError(t, l.killHangingProcesses())
	select {
	case <-oursEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("the process of the last run is still there")
	}
	select {
	case <-otherEnded:
		t.Fatal("a process that is not ours was killed")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestExternalizeServerCommands(t *testing.T) {
	for name, want := range map[string]string{"skysocks": "skysocks-srv", "skynet": "skynet-srv", "skychat": "skychat"} {
		pc := appcommon.ProcConfig{ProcArgs: []string{"--port", "3"}}
		require.NoError(t, externalize(&pc, name))
		require.Equal(t, []string{"app", want, "--port", "3"}, pc.ProcArgs)
	}
}
