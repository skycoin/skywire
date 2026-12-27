//go:build !tinygo

// Package appevent pkg/app/appevent/broadcaster_slow_test.go c2-vis-appsvc
package appevent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appcommon"
)

// One slow answer must not cost an app its later events, a lost connection does.
func TestBroadcasterSlowClientStays(t *testing.T) {
	newClient := func(notify func(ctx context.Context) error) *MockRPCClient {
		c := new(MockRPCClient)
		c.On("Close").Return(nil)
		c.On("Hello").Return(&appcommon.Hello{ProcKey: appcommon.RandProcKey(), EventSubs: map[string]bool{TCPDial: true}})
		c.On("Notify", mock.Anything, mock.Anything).Return(func(ctx context.Context, _ *Event) error { return notify(ctx) })
		return c
	}
	slow := newClient(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	gone := newClient(func(context.Context) error { return errors.New("connection is shut down") })

	bc := NewBroadcaster(nil, 5*time.Millisecond)
	bc.AddClient(slow)
	bc.AddClient(gone)
	for i := range eventsMissedMax {
		require.Equal(t, i > 0, len(bc.clients) == 1)
		require.NoError(t, bc.Broadcast(t.Context(), NewEvent(TCPDial, struct{}{})))
	}
	require.Empty(t, bc.clients, "an app that never answers is dropped in the end")
	gone.AssertNumberOfCalls(t, "Notify", 1)
	slow.AssertNumberOfCalls(t, "Notify", eventsMissedMax)
}
