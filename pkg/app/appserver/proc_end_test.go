//go:build !js

// Package appserver pkg/app/appserver/proc_end_test.go c2-vis-appsvc
package appserver

import (
	"context"
	"errors"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appevent"
)

// within fails the test when f does not return in time.
func within(t *testing.T, limit time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("not done within %s", limit)
	}
}

func requireGone(t *testing.T, m *procManager, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, ok := m.ProcByName(name) //nolint:errcheck // the app is of no use here
		return !ok
	}, 5*time.Second, 10*time.Millisecond)
}

func inProcessConf(run appcommon.AppFunc) appcommon.ProcConfig {
	return appcommon.ProcConfig{AppName: "app", ProcKey: appcommon.RandProcKey(), RunFunc: run}
}

// An app that fails before it connects must end like any other, and its error must be seen.
func TestInProcessAppEndsBeforeItConnects(t *testing.T) {
	m := newManager(t)
	defer func() { _ = m.Close() }() //nolint

	boom := errors.New("boom")
	release := make(chan struct{})
	var proc *Proc
	within(t, 5*time.Second, func() {
		go func() {
			for proc == nil {
				if p, ok := m.ProcByName("app"); ok {
					proc = p
				}
			}
			close(release)
		}()
		_, err := m.Start(inProcessConf(func(context.Context, []string) error { return boom }))
		require.NoError(t, err)
	})
	<-release
	within(t, 5*time.Second, func() { require.ErrorIs(t, proc.Wait(), boom) })
	require.False(t, proc.StopRequested())
	requireGone(t, m, "app")
	appErr, _ := m.ErrorByName("app")
	require.Equal(t, "boom", appErr)
	m.mx.RLock()
	defer m.mx.RUnlock()
	require.Empty(t, m.procsByKey)
}

// A stopped app that never connected must not hold up the stop, and its end is no failure.
func TestInProcessAppStopBeforeItConnects(t *testing.T) {
	m := newManager(t)
	defer func() { _ = m.Close() }() //nolint

	conf := inProcessConf(nil)
	conf.RunFunc = func(ctx context.Context, _ []string) error {
		_, _ = appcommon.ProcConfigFromEnv() //nolint:errcheck // tells the start that the config was read
		<-ctx.Done()
		return ctx.Err()
	}
	_, err := m.Start(conf)
	require.NoError(t, err)
	proc, ok := m.ProcByName("app")
	require.True(t, ok)
	within(t, 5*time.Second, func() { require.NoError(t, m.Stop("app")) })
	require.True(t, proc.StopRequested())
	require.NoError(t, proc.Wait())
}

// An external app that ignores the stop signal is killed.
func TestExternalAppIgnoringStopIsKilled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh")
	}
	m := newManager(t)
	defer func() { _ = m.Close() }() //nolint

	_, err := m.Start(appcommon.ProcConfig{
		AppName: "stubborn", ProcKey: appcommon.RandProcKey(),
		BinaryLoc: "/bin/sh", ProcArgs: []string{"-c", `trap "" INT; exec sleep 60`},
	})
	require.NoError(t, err)
	proc, ok := m.ProcByName("stubborn")
	require.True(t, ok)
	proc.stopGrace = 300 * time.Millisecond
	time.Sleep(300 * time.Millisecond) // for the trap
	within(t, 10*time.Second, func() { require.NoError(t, m.Stop("stubborn")) })
}

// A registered app that disconnects frees its name and its key, although one of its calls
// may still wait. A late Deregister with the old key must not hit the next run.
func TestRegisteredAppDisconnect(t *testing.T) {
	m := newManager(t)
	defer func() { _ = m.Close() }() //nolint

	conf := appcommon.ProcConfig{AppName: "ext", ProcKey: appcommon.RandProcKey(), AppSrvAddr: m.Addr().String()}
	oldKey, err := m.Register(conf)
	require.NoError(t, err)
	conn, closers, err := appevent.DoReqHandshake(conf, appevent.NewSubscriber())
	require.NoError(t, err)
	require.NotEmpty(t, closers)
	proc, ok := m.ProcByName("ext")
	require.True(t, ok)
	require.Eventually(t, proc.connected, 5*time.Second, 10*time.Millisecond)

	_, err = m.Register(appcommon.ProcConfig{AppName: "ext", ProcKey: appcommon.RandProcKey()})
	require.ErrorIs(t, err, ErrAppAlreadyStarted, "a connected app keeps its name")

	require.NoError(t, conn.Close())
	requireGone(t, m, "ext")

	newKey, err := m.Register(appcommon.ProcConfig{AppName: "ext", ProcKey: appcommon.RandProcKey()})
	require.NoError(t, err)
	require.ErrorIs(t, m.Deregister(oldKey), ErrNoSuchApp)
	_, ok = m.ProcByName("ext") //nolint
	require.True(t, ok)
	within(t, 5*time.Second, func() { require.NoError(t, m.Deregister(newKey)) })
}

func TestEndNotifyConn(t *testing.T) {
	a, b := net.Pipe()
	c := &endNotifyConn{Conn: a, ended: make(chan struct{})}
	require.NoError(t, b.Close())
	for range 2 {
		_, err := c.Read(make([]byte, 1))
		require.Error(t, err)
	}
	<-c.ended
}
