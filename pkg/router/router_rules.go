// Package router pkg/router/router_rules.go c2-net-routing
// router_rules.go contains rule and route group management logic.
package router

import (
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/routing"
)

// sortMuxInfos orders by route descriptor, since map order reshuffled the UI and CLI rows
// on each refresh.
func sortMuxInfos(out []MuxInfo) {
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := &out[i].Desc, &out[j].Desc
		if a, b := di.DstPK().String(), dj.DstPK().String(); a != b {
			return a < b
		}
		if a, b := di.SrcPK().String(), dj.SrcPK().String(); a != b {
			return a < b
		}
		if a, b := di.DstPort(), dj.DstPort(); a != b {
			return a < b
		}
		return di.SrcPort() < dj.SrcPort()
	})
}

// Saves `rules` to the routing table.
func (r *router) SaveRoutingRules(rules ...routing.Rule) error {
	for _, rule := range rules {
		if err := r.rt.SaveRule(rule); err != nil {
			r.logger.WithError(err).Error("Error saving rule to routing table")
			return fmt.Errorf("routing table: %w", err)
		}

		r.logger.Debugf("Save new Routing Rule with ID %d %s", rule.KeyRouteID(), rule)
	}

	return nil
}

func (r *router) ReserveKeys(n int) ([]routing.RouteID, error) {
	ids, err := r.rt.ReserveKeys(n)
	if err != nil {
		r.logger.WithError(err).Error("Error reserving IDs")
	}

	return ids, err
}

func (r *router) popNoiseRouteGroup(desc routing.RouteDescriptor) (*NoiseRouteGroup, bool) {
	r.mx.Lock()
	defer r.mx.Unlock()

	nrg, ok := r.rgsNs[desc]
	if !ok {
		return nil, false
	}

	delete(r.rgsNs, desc)

	return nrg, true
}

func (r *router) noiseRouteGroup(desc routing.RouteDescriptor) (*NoiseRouteGroup, bool) {
	r.mx.Lock()
	defer r.mx.Unlock()

	nrg, ok := r.rgsNs[desc]

	return nrg, ok
}

// RouteGroupHops returns the forward hops for desc or its inversion, since the two sides key
// mirrored descriptors.
func (r *router) RouteGroupHops(desc routing.RouteDescriptor) []RouteHopInfo {
	if nrg, ok := r.noiseRouteGroup(desc); ok && nrg != nil {
		return nrg.RouteHopDetails()
	}
	inv := desc.Invert()
	if nrg, ok := r.noiseRouteGroup(inv); ok && nrg != nil {
		return nrg.RouteHopDetails()
	}
	return nil
}

// RouteGroupMuxInfo implements Router. Tries desc and its inversion
// in case the rg is keyed by the mirrored descriptor.
func (r *router) RouteGroupMuxInfo(desc routing.RouteDescriptor) (MuxInfo, bool) {
	if nrg, ok := r.noiseRouteGroup(desc); ok && nrg != nil && nrg.rg != nil {
		return nrg.rg.MuxStats(), true
	}
	inv := desc.Invert()
	if nrg, ok := r.noiseRouteGroup(inv); ok && nrg != nil && nrg.rg != nil {
		return nrg.rg.MuxStats(), true
	}
	return MuxInfo{}, false
}

// RouteGroupMuxInfoForApp returns mux snapshots of established groups tagged appName,
// not those still initializing.
func (r *router) RouteGroupMuxInfoForApp(appName string) []MuxInfo {
	if appName == "" {
		return nil
	}
	r.mx.Lock()
	rgs := make([]*NoiseRouteGroup, 0, len(r.rgsNs))
	for _, nrg := range r.rgsNs {
		if nrg != nil && nrg.rg != nil {
			rgs = append(rgs, nrg)
		}
	}
	r.mx.Unlock()

	out := make([]MuxInfo, 0, len(rgs))
	in := make([]shapeInput, 0, len(rgs))
	for _, nrg := range rgs {
		if nrg.rg.AppName() != appName {
			continue
		}
		out = append(out, nrg.rg.MuxStats())
		in = append(in, shapeInputOf(nrg.rg))
	}
	// Before the sort: in is parallel to out as collected.
	applySessionShapes(out, in)
	r.applyRouteBounds(out)
	sortMuxInfos(out)
	return out
}

// RouteGroupMuxInfoAll returns a mux snapshot of every established group, for
// `cli visor state`.
func (r *router) RouteGroupMuxInfoAll() []MuxInfo {
	r.mx.Lock()
	rgs := make([]*NoiseRouteGroup, 0, len(r.rgsNs))
	for _, nrg := range r.rgsNs {
		if nrg != nil && nrg.rg != nil {
			rgs = append(rgs, nrg)
		}
	}
	r.mx.Unlock()

	out := make([]MuxInfo, 0, len(rgs))
	in := make([]shapeInput, 0, len(rgs))
	for _, nrg := range rgs {
		out = append(out, nrg.rg.MuxStats())
		in = append(in, shapeInputOf(nrg.rg))
	}
	// Before the sort: in is parallel to out as collected.
	applySessionShapes(out, in)
	r.applyRouteBounds(out)
	sortMuxInfos(out)
	return out
}

// NoteTunnelEvent records an app's tunnel event on the group at localPort (source or dest
// port), re-stamping TunnelRole if role is set.
func (r *router) NoteTunnelEvent(localPort routing.Port, event, reason, role string) bool {
	if localPort == 0 || event == "" {
		return false
	}
	r.mx.Lock()
	var rg *RouteGroup
	for desc, nrg := range r.rgsNs {
		if nrg == nil || nrg.rg == nil {
			continue
		}
		if desc.SrcPort() == localPort || desc.DstPort() == localPort {
			rg = nrg.rg
			break
		}
	}
	r.mx.Unlock()
	if rg == nil {
		return false
	}
	rg.SetTunnelRole(role)
	rg.noteTunnelEvent(event, reason)
	return true
}

// appRouteGroupCloseTimeout bounds the wait for close handshakes, so a dead transport cannot
// hold the RPC open.
const appRouteGroupCloseTimeout = 5 * time.Second

// CloseRouteGroupsForApp closes all of an app's groups, since never-delivered ones are never
// reaped. It de-registers them before closing.
func (r *router) CloseRouteGroupsForApp(appName string) int {
	if appName == "" {
		return 0
	}

	type victim struct {
		desc routing.RouteDescriptor
		nrg  *NoiseRouteGroup
		rg   *RouteGroup
	}

	r.mx.Lock()
	victims := make([]victim, 0, len(r.rgsNs))
	for desc, nrg := range r.rgsNs {
		if nrg == nil || nrg.rg == nil || nrg.rg.AppName() != appName {
			continue
		}
		delete(r.rgsNs, desc)
		victims = append(victims, victim{desc: desc, nrg: nrg, rg: nrg.rg})
	}
	// Also close groups still handshaking, or they land in rgsNs with nobody to close them.
	for desc, rg := range r.rgsRaw {
		if rg == nil || rg.AppName() != appName {
			continue
		}
		delete(r.rgsRaw, desc)
		victims = append(victims, victim{desc: desc, rg: rg})
	}
	r.mx.Unlock()

	if len(victims) == 0 {
		return 0
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	for _, v := range victims {
		// The reason rides the group_closed mux event RouteGroup.close emits.
		v.rg.setCloseReason("app stopped: " + appName)
		// The faithful-UDP sibling's lifetime is coupled to the reliable
		// route (#2607), same as the rules-GC reap path.
		r.closeDatagramSibling(v.desc)
		wg.Go(func() {
			var err error
			if v.nrg != nil {
				err = v.nrg.Close()
			} else {
				err = v.rg.Close()
			}
			if err != nil {
				r.logger.WithError(err).
					WithField("app_name", appName).
					WithField("rt_desc", v.desc.String()).
					Debug("Failed to close the stopped app's route group.")
			}
		})
	}
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(appRouteGroupCloseTimeout):
		r.logger.WithField("app_name", appName).
			WithField("groups", len(victims)).
			Warn("Timed out waiting for the stopped app's route groups to close; they are de-registered regardless.")
	}

	r.logger.WithField("app_name", appName).
		WithField("groups", len(victims)).
		Debug("Closed the stopped app's route groups.")

	return len(victims)
}

// SetMuxDirectionForApp pins direction on the app's groups with their peers. Non-directional
// ones count as errors.
func (r *router) SetMuxDirectionForApp(appName string, mode byte) (int, error) {
	if appName == "" {
		return 0, fmt.Errorf("app name required")
	}
	r.mx.Lock()
	rgs := make([]*NoiseRouteGroup, 0, len(r.rgsNs))
	for _, nrg := range r.rgsNs {
		if nrg != nil && nrg.rg != nil && nrg.rg.AppName() == appName {
			rgs = append(rgs, nrg)
		}
	}
	r.mx.Unlock()
	if len(rgs) == 0 {
		return 0, fmt.Errorf("no active route group for app %q", appName)
	}

	applied := 0
	var lastErr error
	for _, nrg := range rgs {
		if err := nrg.rg.SetDirectionPin(mode); err != nil {
			lastErr = err
			continue
		}
		applied++
	}
	if applied == 0 {
		return 0, fmt.Errorf("direction pin applied to none of app %q's %d route group(s): %w", appName, len(rgs), lastErr)
	}
	return applied, nil
}

func (r *router) initializingRouteGroup(desc routing.RouteDescriptor) (*RouteGroup, bool) {
	r.mx.Lock()
	defer r.mx.Unlock()

	rg, ok := r.rgsRaw[desc]

	return rg, ok
}

func (r *router) popRawRouteGroup(desc routing.RouteDescriptor) (*RouteGroup, bool) {
	r.mx.Lock()
	defer r.mx.Unlock()

	rg, ok := r.rgsRaw[desc]
	if !ok {
		return nil, false
	}

	delete(r.rgsRaw, desc)

	return rg, true
}

func (r *router) removeNoiseRouteGroup(desc routing.RouteDescriptor) {
	r.mx.Lock()
	defer r.mx.Unlock()

	delete(r.rgsNs, desc)
}

// datagramRouteGroup returns the faithful-UDP group for desc, kept in its own map (#2607).
func (r *router) datagramRouteGroup(desc routing.RouteDescriptor) (*DatagramRouteGroup, bool) {
	r.mx.Lock()
	defer r.mx.Unlock()

	dg, ok := r.rgsDatagrams[desc]

	return dg, ok
}

// setDatagramRouteGroup registers the datagram group for desc, closing any previous one so
// its pump does not leak.
func (r *router) setDatagramRouteGroup(desc routing.RouteDescriptor, dg *DatagramRouteGroup) {
	r.mx.Lock()
	old, ok := r.rgsDatagrams[desc]
	r.rgsDatagrams[desc] = dg
	r.mx.Unlock()

	if ok && old != nil && old != dg {
		if err := old.Close(); err != nil {
			r.logger.WithError(err).Debugf("Failed to close replaced datagram route group %s", desc.String())
		}
	}
}

// removeDatagramRouteGroup de-registers the datagram route group for desc. The
// caller owns closing the group; this only drops the dispatch mapping.
func (r *router) removeDatagramRouteGroup(desc routing.RouteDescriptor) {
	r.mx.Lock()
	defer r.mx.Unlock()

	delete(r.rgsDatagrams, desc)
}

func (r *router) IntroduceRules(rules routing.EdgeRules) error {
	// Save rules immediately to avoid race with incoming transport packets
	if err := r.SaveRoutingRules(rules.Forward, rules.Reverse); err != nil {
		return fmt.Errorf("SaveRoutingRules: %w", err)
	}

	// An existing group means this is an aux leg, never r.accept (#80). Append if live, else
	// buffer it until registration.
	r.mx.Lock()
	if nrg, ok := r.rgsNs[rules.Desc]; ok && nrg != nil && nrg.rg.mux != nil {
		r.mx.Unlock()
		// Use appendRouteToGroup so the DMSG and duplicate-transport guards apply and the peer is
		// handshaked.
		return r.appendRouteToGroup(nrg, rules)
	}
	if _, initializing := r.rgsRaw[rules.Desc]; initializing {
		// Park under r.mx so the group cannot transition rgsRaw -> rgsNs (and
		// drain) between our check and our park, which would strand this leg.
		parked := r.pendingLegs.park(rules.Desc, rules, time.Now())
		r.mx.Unlock()
		if !parked {
			return fmt.Errorf("pending-leg buffer full for initializing route group %s", &rules.Desc)
		}
		r.logger.Debugf("Buffered aux mux leg for initializing route group %s", &rules.Desc)
		return nil
	}
	r.mx.Unlock()

	// This send must not hold r.mx, since AcceptRoutes needs it to drain a full buffer, which
	// deadlocks the router.
	select {
	case r.accept <- acceptEntry{rules: rules, at: time.Now()}:
		return nil
	case <-r.done:
		return io.ErrClosedPipe
	}
}

// RoutesCount returns count of the routes stored within the routing table.
func (r *router) RoutesCount() int {
	return r.rt.Count()
}

// Rules gets all the rules stored within the routing table.
func (r *router) Rules() []routing.Rule {
	return r.rt.AllRules()
}

// Rule fetches rule by the route `id`.
func (r *router) Rule(id routing.RouteID) (routing.Rule, error) {
	return r.rt.Rule(id)
}

// SaveRule stores the `rule` within the routing table.
func (r *router) SaveRule(rule routing.Rule) error {
	return r.rt.SaveRule(rule)
}

// DelRules removes rules associated with `ids` from the routing table.
func (r *router) DelRules(ids []routing.RouteID) {
	rules := make([]routing.Rule, 0, len(ids))
	for _, id := range ids {
		rule, err := r.rt.Rule(id)
		if err != nil {
			r.logger.WithError(err).Errorf("Failed to get rule with ID %d on rule removal", id)
			continue
		}

		rules = append(rules, rule)
	}

	r.rt.DelRules(ids)

	for _, rule := range rules {
		r.removeRouteGroupOfRule(rule)
	}
}

// RemoveRouteDescriptor removes route group rule.
func (r *router) RemoveRouteDescriptor(desc routing.RouteDescriptor) {
	rules := r.rt.AllRules()
	for _, rule := range rules {
		if rule.Type() != routing.RuleReverse {
			continue
		}

		rd := rule.RouteDescriptor()
		if rd.DstPK() == desc.DstPK() && rd.DstPort() == desc.DstPort() && rd.SrcPort() == desc.SrcPort() {
			r.rt.DelRules([]routing.RouteID{rule.KeyRouteID()})
			return
		}
	}
}
