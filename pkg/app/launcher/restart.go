// Package launcher pkg/app/launcher/restart.go c2-vis-appsvc
package launcher

import (
	"context"
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appserver"
)

const (
	// restartBackoff is the pause between the end of an app and its first restart.
	restartBackoff = time.Second
	// restartBackoffMax bounds the pause, which doubles while the app keeps ending.
	restartBackoffMax = time.Minute
	// restartSettled is how long an app has to run for the pause to start small again.
	restartSettled = time.Minute
)

// appRestart is the restart state of one app.
type appRestart struct {
	pause  time.Duration
	cancel context.CancelFunc // ends the pending restart, nil when none is pending
}

// errAppEndedAtOnce stands in for the exit error of an app that was gone before it could be
// watched.
var errAppEndedAtOnce = errors.New("the app ended right after its start")

// watchAndRestart waits for the end of a run and starts the app again if its RestartPolicy
// says so. proc is nil when the app ended before it could be looked up. An app that was told to stop is left alone, StopApp handles RestartAlways itself.
func (l *AppLauncher) watchAndRestart(name string, proc *appserver.Proc, args, envs []string, launcherMode string, policy appcommon.RestartPolicy) {
	log := l.log.WithField("func", "watchAndRestart").
		WithField("app_name", name).
		WithField("policy", string(policy))

	started := time.Now()
	exitErr := errAppEndedAtOnce
	if proc != nil {
		exitErr = proc.Wait()
		if proc.StopRequested() {
			return
		}
	}
	if policy != appcommon.RestartAlways && exitErr == nil {
		return
	}

	ran := time.Since(started)
	for {
		pause, pending := l.restartPlan(name, ran)
		log.WithError(exitErr).WithField("pause", pause).Info("App ended by itself, starting it again after a pause")
		select {
		case <-time.After(pause):
		case <-pending.Done():
			return
		}

		l.mx.Lock()
		if pending.Err() != nil {
			l.mx.Unlock()
			return
		}
		err := l.startAppWithMode(name, args, envs, launcherMode)
		if r := l.restarts[name]; r != nil && err == nil {
			r.cancel()
			r.cancel = nil
		}
		l.mx.Unlock()
		if err == nil || errors.Is(err, appserver.ErrClosed) ||
			errors.Is(err, appserver.ErrAppAlreadyStarted) || errors.Is(err, ErrAppNotFound) {
			return
		}
		log.WithError(err).Error("auto-restart failed")
		exitErr, ran = err, 0
	}
}

// restartPlan returns the pause before the next restart of an app that ran for ran, and a
// context that ends when the operator stops or starts the app in the meantime.
func (l *AppLauncher) restartPlan(name string, ran time.Duration) (time.Duration, context.Context) {
	l.mx.Lock()
	defer l.mx.Unlock()
	if l.restarts == nil {
		l.restarts = make(map[string]*appRestart)
	}
	r := l.restarts[name]
	if r == nil {
		r = &appRestart{}
		l.restarts[name] = r
	}
	if r.cancel != nil {
		r.cancel()
	}
	if r.pause == 0 || ran >= restartSettled {
		r.pause = restartBackoff
	} else {
		r.pause = min(2*r.pause, restartBackoffMax)
	}
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // kept in r
	r.cancel = cancel
	return r.pause, ctx
}

// restartCancel forgets the restart state of an app and reports whether a restart was
// pending. Call it with the lock held.
func (l *AppLauncher) restartCancel(name string) bool {
	r := l.restarts[name]
	if r == nil {
		return false
	}
	delete(l.restarts, name)
	if r.cancel == nil {
		return false
	}
	r.cancel()
	return true
}
