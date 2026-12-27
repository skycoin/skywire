// Package clirpc cmd/skywire-cli/commands/rpc/appwatch_test.go c4-vis-cli
package clirpc

import (
	"context"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type appStub struct {
	visorapi.API
	state appserver.AppState
	err   error
}

func (a *appStub) App(string) (*appserver.AppState, error) { return &a.state, a.err }

func TestAppEnded(t *testing.T) {
	stopped := &appStub{}
	stopped.state.Status = appserver.AppStatusStopped
	require.ErrorContains(t, AppEnded(context.Background(), stopped, "a", time.Millisecond), "app exited")
	require.ErrorIs(t, AppEnded(context.Background(), &appStub{err: rpc.ErrShutdown}, "a", time.Millisecond), rpc.ErrShutdown)

	running := &appStub{}
	running.state.Status = appserver.AppStatusRunning
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	require.NoError(t, AppEnded(ctx, running, "a", time.Millisecond))
}

func TestStartingContext(t *testing.T) {
	ctx, cancel, _ := StartingContext(1)
	defer cancel()
	running, cancelRunning, started := StartingContext(1)
	defer cancelRunning()
	started()
	<-ctx.Done()
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, running.Err(), "the timeout is only for the start")
}
