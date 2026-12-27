// Package skysocksc cmd/skywire-cli/commands/proxy/route_pin.go c4-vis-cli
package skysocksc

import (
	"fmt"
	"io"
	"time"
)

// legPinner is the slice of visor.API that installing a pin needs. Narrow so
// the cold path can be tested against a stub instead of the whole API.
type legPinner interface {
	muxLegAPI
}

// routePinBudget bounds the whole `proxy start --route` pin, both the wait for the group and
// the leg installs, which can take minutes on a cold start.
const routePinBudget = 90 * time.Second

// routePinPoll is how often the group is re-checked while it is not yet there.
const routePinPoll = 500 * time.Millisecond

// pinRoutes installs the pinned routes within budget, says when it waits, and errors if a
// pin is not on the group, since reconcileLegs returns no error for a failed add.
func pinRoutes(rpc legPinner, app string, targets []routePair, budget time.Duration, out io.Writer) (legReconcile, error) {
	var (
		res      legReconcile
		err      error
		deadline = time.Now().Add(budget)
		said     bool
	)
	for {
		res, err = reconcileLegs(rpc, app, 0, targets, true)
		if err == nil {
			break
		}
		if !said {
			fmt.Fprintf(out, "waiting for %s's route group before pinning %d route(s)...\n", app, len(targets)) //nolint:errcheck,gosec
			said = true
		}
		if time.Now().After(deadline) {
			return res, fmt.Errorf("no route group to pin after %v: %w", budget, err)
		}
		time.Sleep(routePinPoll)
	}
	if got := len(res.added) + res.existing; got < len(targets) {
		return res, fmt.Errorf("%d of %d pinned route(s) could not be installed on %s's route group (see the add-leg errors above); the session is NOT running on the pinned route",
			len(targets)-got, len(targets), app)
	}
	return res, nil
}
