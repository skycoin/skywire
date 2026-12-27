// Package clirpc cmd/skywire-cli/commands/rpc/appwatch.go c4-vis-cli
package clirpc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// StartingContext is canceled after timeout seconds, or never for 0, unless
// started is called first. A session that runs must not end by the timeout.
func StartingContext(timeout int) (ctx context.Context, cancel context.CancelFunc, started func()) {
	ctx, cancel = context.WithCancel(context.Background())
	if timeout <= 0 {
		return ctx, cancel, func() {}
	}
	timer := time.AfterFunc(time.Duration(timeout)*time.Second, cancel)
	return ctx, cancel, func() { timer.Stop() }
}

// AppEnded waits until the app is no longer running and returns why, or nil
// once ctx is done.
func AppEnded(ctx context.Context, client visorapi.API, app string, poll time.Duration) error {
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		state, err := client.App(app)
		if ConnectionLost(err) {
			// The log stream ended with it, so there is nothing left to follow.
			return fmt.Errorf("connection to the visor lost: %w", err)
		}
		if err != nil || state == nil {
			continue
		}
		if state.Status == appserver.AppStatusErrored || state.Status == appserver.AppStatusStopped {
			return errors.New("app exited: " + AppEndReason(state))
		}
	}
}

// AppEndReason is the message an ended app left, or where to look for one.
func AppEndReason(state *appserver.AppState) string {
	if state.DetailedStatus == "" || state.DetailedStatus == appserver.AppDetailedStatusStopped {
		return "(check visor logs for details)"
	}
	return state.DetailedStatus
}
