// Package appcommon pkg/app/appcommon/unset_env_test.go the internal app env cleanup
package appcommon

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// An exiting app's env cleanup waits for a start in progress, so it cannot
// remove the PROC_CONFIG a restarted instance has not read yet.
func TestUnsetInternalAppEnvWaitsForStart(t *testing.T) {
	t.Setenv("SKYWIRE_TEST_UNSET", "")
	require.NoError(t, os.Unsetenv("SKYWIRE_TEST_UNSET"))
	SetInternalAppEnv(ProcKey{2}, []string{"SKYWIRE_TEST_UNSET=1"})
	AcquireInternalAppStart(ProcKey{1})
	done := make(chan struct{})
	go func() {
		UnsetInternalAppEnv(ProcKey{2}, []string{"SKYWIRE_TEST_UNSET=1"})
		close(done)
	}()

	time.Sleep(50 * time.Millisecond)
	require.Equal(t, "1", os.Getenv("SKYWIRE_TEST_UNSET"), "removed during a start")

	ReleaseInternalAppStart(ProcKey{1})
	<-done
	_, set := os.LookupEnv("SKYWIRE_TEST_UNSET")
	require.False(t, set)
}

// A restarted app sets the same vars as the instance it replaces. The old
// instance exiting afterwards must not remove them (DMSG_SRV_COUNT for the
// vpn-client, which then refused to start).
func TestUnsetInternalAppEnvKeepsNewerInstance(t *testing.T) {
	t.Setenv("SKYWIRE_TEST_RESTART", "")
	require.NoError(t, os.Unsetenv("SKYWIRE_TEST_RESTART"))
	SetInternalAppEnv(ProcKey{3}, []string{"SKYWIRE_TEST_RESTART=old"})
	SetInternalAppEnv(ProcKey{4}, []string{"SKYWIRE_TEST_RESTART=new"})

	UnsetInternalAppEnv(ProcKey{3}, []string{"SKYWIRE_TEST_RESTART=old"})
	require.Equal(t, "new", os.Getenv("SKYWIRE_TEST_RESTART"))

	UnsetInternalAppEnv(ProcKey{4}, []string{"SKYWIRE_TEST_RESTART=new"})
	_, set := os.LookupEnv("SKYWIRE_TEST_RESTART")
	require.False(t, set)
}

// A var the process already had, like the HOME the launcher passes to every
// app, survives an app exiting. On Android an unset HOME sends the next
// os.UserHomeDir to /sdcard.
func TestUnsetInternalAppEnvKeepsProcessVars(t *testing.T) {
	t.Setenv("SKYWIRE_TEST_HOME", "/home/visor")
	t.Setenv("SKYWIRE_TEST_APPVAR", "")
	require.NoError(t, os.Unsetenv("SKYWIRE_TEST_APPVAR"))
	envs := []string{"SKYWIRE_TEST_HOME=/home/visor", "SKYWIRE_TEST_APPVAR=1"}
	SetInternalAppEnv(ProcKey{5}, envs)
	require.Equal(t, "1", os.Getenv("SKYWIRE_TEST_APPVAR"))

	UnsetInternalAppEnv(ProcKey{5}, envs)
	require.Equal(t, "/home/visor", os.Getenv("SKYWIRE_TEST_HOME"))
	_, set := os.LookupEnv("SKYWIRE_TEST_APPVAR")
	require.False(t, set)
}

// A visor started by another visor, as after a Windows update, inherits its
// PROC_CONFIG. An app that read it would never answer the new visor.
func TestSetInternalAppEnvReplacesInheritedProcConfig(t *testing.T) {
	old := ProcConfig{AppName: "old", ProcKey: ProcKey{6}}
	t.Setenv(EnvProcConfig, string(old.encodeJSON()))
	conf := ProcConfig{AppName: "new", ProcKey: ProcKey{7}}

	read := AcquireInternalAppStart(conf.ProcKey)
	SetInternalAppEnv(conf.ProcKey, conf.Envs())
	got, err := ProcConfigFromEnv()
	ReleaseInternalAppStart(conf.ProcKey)
	require.NoError(t, err)
	require.Equal(t, conf.ProcKey, got.ProcKey)
	select {
	case <-read:
	default:
		t.Fatal("the start still waits for the app to read its config")
	}

	t.Setenv("SKYWIRE_TEST_KEPT", "1")
	for _, env := range EnvironWithoutInternalApps() {
		require.NotContains(t, env, EnvProcConfig+"=")
	}
	require.Contains(t, EnvironWithoutInternalApps(), "SKYWIRE_TEST_KEPT=1")
	UnsetInternalAppEnv(conf.ProcKey, conf.Envs())
}
