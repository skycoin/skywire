// Package router pkg/router/leg_hops_match.go c2-net-routing
//
// leg.hops_match keeps one hop length per packet-level group, to limit reordering and hide
// the exit relationship. Automatic leg adds check legHopsMatch, `mux add` does not.
package router

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// legHopsTarget is the hop count automatically added legs must have, that of the first live
// leg. 0 means no constraint.
func (rg *RouteGroup) legHopsTarget() int {
	if rg == nil || !rg.knBool(routersettings.LegHopsMatch) {
		return 0
	}
	first := rg.firstLegTpID()
	if first == (uuid.UUID{}) {
		return 0
	}
	return len(rg.legHopsFor(first))
}

// legHopsMatch reports whether a leg with forward route fwd may join rg under
// leg.hops_match. An unknown route (nil fwd) never matches a known target.
func (rg *RouteGroup) legHopsMatch(fwd []routing.Hop) bool {
	target := rg.legHopsTarget()
	return target == 0 || len(fwd) == target
}

// errNoLegGrown is a grow that returned without error but added nothing — no
// plan, no route, no other direct transport. It is not a take.
var errNoLegGrown = errors.New("no leg grown")

// growAtHopLength dials a leg of g's own length when the pool has none takeable, at most
// once per pool.leg_interval.
func (rg *RouteGroup) growAtHopLength(now time.Time, reason string, grow func(*RouteGroup) error) {
	hops := rg.legHopsTarget()
	if grow == nil || hops == 0 {
		return
	}
	rg.mu.Lock()
	rg.poolLastTake = now
	rg.mu.Unlock()
	if err := grow(nil); err != nil {
		rg.logger.WithError(err).Debugf("Pool arbiter: no pooled chain of %d hop(s) and none could be dialed", hops)
		return
	}
	rg.notePoolLegTaken(poolCandidate{}, now, reason,
		fmt.Sprintf("dialed at %d hop(s); no pooled chain of that length (leg.hops_match)", hops))
}
