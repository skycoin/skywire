// Package visor pkg/visor/api_routing.go c3-vis-core
// api_routing.go contains routing rule and route group API methods.
package visor

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// RoutingRules implements API.
func (v *Visor) RoutingRules() ([]routing.Rule, error) {
	if v.router == nil {
		return nil, nil
	}
	return v.router.Rules(), nil
}

// RoutingRule implements API.
func (v *Visor) RoutingRule(key routing.RouteID) (routing.Rule, error) {
	return v.router.Rule(key)
}

// SaveRoutingRule implements API.
func (v *Visor) SaveRoutingRule(rule routing.Rule) error {
	return v.router.SaveRule(rule)
}

// RemoveRoutingRule implements API.
func (v *Visor) RemoveRoutingRule(key routing.RouteID) error {
	v.router.DelRules([]routing.RouteID{key})
	return nil
}

// RouteGroups implements API. Returns one entry per active route group on
// the visor, with the descriptor, hop path, and initiator flag.
//
// The previous implementation walked v.router.Rules() looking for Reverse
// rules and then dereferenced the matching forward rule via NextRouteID().
// Reverse (Consume) rules don't carry a NextRouteID, so the lookup always
// failed and this function returned an empty list. We now drive directly
// off the router's active route-group set (rgsNs) via ActiveRouteStatuses,
// which already holds the descriptor, hops, and initiator flag.
// RoutingStats implements API. Returns this visor's routing-table observability
// counters (live rule count, route-ID high-water, per-type breakdown). On a
// relay these are how the soak harness detects rule/reserved-ID leaks.
func (v *Visor) RoutingStats() (routing.RoutingTableStats, error) {
	if v.router == nil {
		return routing.RoutingTableStats{}, nil
	}
	return v.router.RoutingTableStats(), nil
}

func (v *Visor) RouteGroups() (rgs []visorapi.RouteGroupInfo, err error) {
	if v.router == nil {
		return nil, nil
	}

	defer func() {
		if r := recover(); r != nil {
			rgs = nil
			err = fmt.Errorf("recovered panic in RouteGroups: %v", r)
		}
	}()

	statuses := v.router.ActiveRouteStatuses()
	rgs = make([]visorapi.RouteGroupInfo, 0, len(statuses))
	for _, s := range statuses {
		info := visorapi.RouteGroupInfo{
			Desc: routing.RouteDescriptorFields{
				DstPK:   s.LocalPK,
				SrcPK:   s.RemotePK,
				DstPort: s.LocalPort,
				SrcPort: s.RemotePort,
			},
			Initiator: s.Initiator,
		}
		// Primary forward + reverse rules are the first entries in the
		// mux transport set (mux secondaries follow at index 1+).
		if len(s.Transports) > 0 {
			info.FwdRuleID = s.Transports[0].FwdRuleID
			info.ConsumeRuleID = s.Transports[0].RvsRuleID
			info.FwdNextTpID = s.Transports[0].ID.String()
		}
		if len(s.Hops) > 0 {
			hops := make([]visorapi.RouteHopInfo, len(s.Hops))
			for i, h := range s.Hops {
				hops[i] = visorapi.RouteHopInfo{TpID: h.TpID, From: h.From, To: h.To, TpType: h.TpType}
			}
			info.Hops = hops
		}
		rgs = append(rgs, info)
	}

	return rgs, nil
}

// RouteGroupMuxInfo implements API. Returns per-mux-leg byte/packet/
// latency counters for every active route group tagged with the
// named app. The visor's router holds the rg's; we just transcribe
// the internal MuxInfo into the wire-friendly visor-level shape.
func (v *Visor) RouteGroupMuxInfo(appName string) ([]visorapi.MuxRouteGroupInfo, error) {
	if v.router == nil {
		return nil, nil
	}
	return muxRouteGroupInfoFrom(v.routeGroupMuxInfoForApp(appName)), nil
}

// AllRouteGroupMuxInfo implements API. Returns per-mux-leg counters for
// EVERY active route group on the visor, regardless of app — the
// whole-runtime view surfaced in `cli visor state`. Same transcription
// as RouteGroupMuxInfo, only without the app filter.
func (v *Visor) AllRouteGroupMuxInfo() ([]visorapi.MuxRouteGroupInfo, error) {
	if v.router == nil {
		return nil, nil
	}
	return muxRouteGroupInfoFrom(v.router.RouteGroupMuxInfoAll()), nil
}

// muxRouteGroupInfoFrom transcribes the router's internal MuxInfo slice
// into the wire-friendly visor-level MuxRouteGroupInfo shape. Shared by
// the per-app and all-groups queries so the two stay identical.
func muxRouteGroupInfoFrom(infos []router.MuxInfo) []visorapi.MuxRouteGroupInfo {
	out := make([]visorapi.MuxRouteGroupInfo, 0, len(infos))
	for _, info := range infos {
		entry := visorapi.MuxRouteGroupInfo{
			Desc: routing.RouteDescriptorFields{
				DstPK:   info.Desc.DstPK(),
				SrcPK:   info.Desc.SrcPK(),
				DstPort: info.Desc.DstPort(),
				SrcPort: info.Desc.SrcPort(),
			},
			FarEndPK:           info.FarEndPK,
			AppName:            info.AppName,
			MuxEnabled:         info.MuxEnabled,
			SACKEnabled:        info.SACKEnabled,
			PerFrameNoise:      info.PerFrameNoise,
			Directional:        info.Directional,
			Flipped:            info.Flipped,
			FlipPinned:         info.FlipPinned,
			Distribution:       info.Distribution,
			ReorderPending:     info.ReorderPending,
			ReorderGapAgeMS:    float64(info.ReorderGapAge) / float64(time.Millisecond),
			WriteSeq:           info.WriteSeq,
			FECEnabled:         info.FECEnabled,
			FECRepairBytesSent: info.FECRepairBytesSent,
			FECRepairBytesRecv: info.FECRepairBytesRecv,
			FECReconstructs:    info.FECReconstructs,
			Legs:               make([]visorapi.MuxLegInfo, 0, len(info.Legs)),
			Events:             info.Events,
			Recovery:           info.Recovery,
			TunnelRole:         info.TunnelRole,
			DisjointRoutes:     info.DisjointRoutes,
			LegReserve:         info.LegReserve,
			AgeMS:              info.AgeMS,
			Shape:              info.Shape,
			ShapeTarget:        info.ShapeTarget,
			ShapeSource:        info.ShapeSource,
			ShapeTunnels:       info.ShapeTunnels,
			LastMove:           info.LastMove,
			MoveCounts:         info.MoveCounts,
		}
		for _, leg := range info.Legs {
			entry.AggSentBytes += leg.SentBytes
			entry.AggRecvBytes += leg.RecvBytes
			entry.AggGoodputBps += leg.GoodputBps
			entry.AggGoodputUpBps += leg.GoodputUpBps
			entry.AggGoodputDownBps += leg.GoodputDownBps
			entry.Legs = append(entry.Legs, visorapi.MuxLegInfo{
				Index:            leg.Index,
				TransportID:      leg.TransportID,
				TpType:           leg.TpType,
				RemotePK:         leg.RemotePK,
				Source:           leg.Source,
				LatencyMS:        leg.LatencyMS,
				RouteLatencyMS:   leg.RouteLatencyMS,
				AckDelayMS:       leg.AckDelayMS,
				InflightBytes:    leg.InflightBytes,
				WindowBytes:      leg.WindowBytes,
				Direct:           leg.Direct,
				Hops:             muxHopsFrom(leg.Hops),
				SentBytes:        leg.SentBytes,
				SentPackets:      leg.SentPackets,
				RecvBytes:        leg.RecvBytes,
				RecvPackets:      leg.RecvPackets,
				PayloadBytes:     leg.PayloadBytes,
				DupBytes:         leg.DupBytes,
				RepairBytes:      leg.RepairBytes,
				Retransmits:      leg.Retransmits,
				GoodputBps:       leg.GoodputBps,
				GoodputUpBps:     leg.GoodputUpBps,
				GoodputDownBps:   leg.GoodputDownBps,
				Alive:            leg.Alive,
				Standby:          leg.Standby,
				CapacityPriorBps: leg.CapacityPriorBps,
			})
		}
		out = append(out, entry)
	}
	return out
}

// muxHopsFrom transcribes the router's per-leg RouteHopInfo slice into the
// wire-friendly MuxHopInfo shape (full PKs preserved).
func muxHopsFrom(hops []router.RouteHopInfo) []visorapi.MuxHopInfo {
	if len(hops) == 0 {
		return nil
	}
	out := make([]visorapi.MuxHopInfo, len(hops))
	for i, h := range hops {
		out[i] = visorapi.MuxHopInfo{
			TpID:      h.TpID,
			From:      h.From,
			To:        h.To,
			TpType:    h.TpType,
			LatencyMS: h.LatencyMS,
		}
	}
	return out
}

// ActiveRoutes implements API.
// Returns all active routes with their app associations and live stats.
func (v *Visor) ActiveRoutes() ([]visorapi.AppRouteStatus, error) {
	if v.router == nil {
		return nil, nil
	}

	statuses := v.router.ActiveRouteStatuses()
	appByPort := v.appNamesByPort()

	result := make([]visorapi.AppRouteStatus, 0, len(statuses))
	for _, s := range statuses {
		result = append(result, visorapi.AppRouteStatus{
			AppName: routeGroupAppName(appByPort, s.LocalPort),
			Route:   s,
		})
	}

	return result, nil
}

// appNamesByPort maps each running app's port to its name.
// Names are collected first and their ports looked up outside the Range
// callback, because a pending writer between two RLocks deadlocks.
func (v *Visor) appNamesByPort() map[routing.Port]string {
	appByPort := make(map[routing.Port]string)
	if v.procM == nil {
		return appByPort
	}
	var names []string
	v.procM.Range(func(name string, _ *appserver.Proc) bool {
		names = append(names, name)
		return true
	})
	for _, name := range names {
		if port, err := v.procM.GetAppPort(name); err == nil && port != 0 {
			appByPort[port] = name
		}
	}
	return appByPort
}

// routeGroupAppName is the name `rg ls` shows for a route group: the app
// bound to its local port, else "port:N" as for a skynet forward.
func routeGroupAppName(appByPort map[routing.Port]string, localPort routing.Port) string {
	if name := appByPort[localPort]; name != "" {
		return name
	}
	return fmt.Sprintf("port:%d", localPort)
}

// routeGroupMuxInfoForApp returns the mux snapshots of the route groups
// tagged with appName. A skynet forward's groups carry no such tag, so
// when none match it falls back to the name `rg ls` shows, as port:N.
func (v *Visor) routeGroupMuxInfoForApp(appName string) []router.MuxInfo {
	if infos := v.router.RouteGroupMuxInfoForApp(appName); len(infos) > 0 || appName == "" {
		return infos
	}
	appByPort := v.appNamesByPort()
	var out []router.MuxInfo
	for _, info := range v.router.RouteGroupMuxInfoAll() {
		if routeGroupAppName(appByPort, info.Desc.DstPort()) != appName {
			continue
		}
		if info.AppName == "" {
			info.AppName = appName
		}
		out = append(out, info)
	}
	return out
}

// findRouteDescForApp resolves an active rg's descriptor for the
// named app. Uses the rg's stored AppName tag (set via SetAppName
// at dial time from opts.AppName) rather than registered-app-port
// matching — the rg's descriptor uses an ephemeral source port that
// the procManager.GetAppPort lookup can't see.
//
// port disambiguates when multiple rg's are active for the same app
// (one per concurrent SOCKS5 connection on skysocks-client, and one
// per tunnel under `proxy start --tunnels N`):
//
//   - port == 0 and exactly 1 rg matches → that rg.
//   - port == 0 and >1 rg matches → error listing all candidates,
//     so the caller can pick.
//   - port != 0 → match the rg whose Desc.SrcPort OR Desc.DstPort
//     equals port.
//
// Matching either end is not sloppiness: every rg a skysocks-client
// instance dials to one exit carries the SAME src_port (the app's
// port, 3), so src_port alone can never name a single tunnel. The
// per-rg value is the ephemeral dst_port — which is exactly what
// `proxy mux info` and the mux events (desc.dst_port) already print
// as an rg's port.
func (v *Visor) findRouteDescForApp(appName string, port uint16) (routing.RouteDescriptor, error) {
	if v.router == nil {
		return routing.RouteDescriptor{}, errors.New("router not available")
	}
	return selectRouteDesc(v.routeGroupMuxInfoForApp(appName), appName, port)
}

// selectRouteDesc is the pure selector behind findRouteDescForApp.
func selectRouteDesc(infos []router.MuxInfo, appName string, port uint16) (routing.RouteDescriptor, error) {
	var desc routing.RouteDescriptor
	if len(infos) == 0 {
		return desc, fmt.Errorf("no active route group for app %q", appName)
	}
	if port != 0 {
		// dst_port first: it is the per-rg value, so a dst_port match names
		// exactly one tunnel. src_port is the fallback for the single-rg
		// callers that have always passed it.
		for _, info := range infos {
			if uint16(info.Desc.DstPort()) == port { //nolint:gosec
				return info.Desc, nil
			}
		}
		for _, info := range infos {
			if uint16(info.Desc.SrcPort()) == port { //nolint:gosec
				return info.Desc, nil
			}
		}
		return desc, fmt.Errorf("no rg for app %q with port=%d (matched neither dst_port nor src_port)", appName, port)
	}
	if len(infos) == 1 {
		return infos[0].Desc, nil
	}
	// Ambiguous. Surface every candidate so the caller can pass --rg.
	var b strings.Builder
	fmt.Fprintf(&b, "app %q has %d active rg's; pass --rg <port> (the dst_port below):\n", appName, len(infos))
	for _, info := range infos {
		fmt.Fprintf(&b, "  dst_port=%d  remote=%s  src_port=%d\n",
			info.Desc.DstPort(), info.FarEndPK, info.Desc.SrcPort())
	}
	return desc, errors.New(strings.TrimRight(b.String(), "\n"))
}

// AddMuxRoute implements API. Adds a leg over the caller-supplied
// route to the app's active rg. The hop lists have the same shape
// 'cli route calc' emits, so the natural workflow is
//
//	skywire cli route calc <peer-pk> --json | skywire cli proxy mux-add
//
// rgPort disambiguates when the app has multiple concurrent rg's —
// the rg's own port as 'mux info' prints it (desc.dst_port), or its
// src_port; 0 auto-picks when there's exactly one. Auto-pick a
// disjoint route on the visor side is deferred — callers pick the
// route explicitly for now.
func (v *Visor) AddMuxRoute(appName string, fwd, rev []routing.Hop, rgPort uint16) error {
	if v.router == nil {
		return errors.New("router not available")
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return err
	}
	return v.router.AddMuxRouteByHops(desc, fwd, rev)
}

// GrowMuxRoute implements API. Adds disjoint legs to the app's active rg
// until it has `target` total legs (or route planning can no longer find
// a disjoint path), for failover redundancy. minHops floors the added
// legs' hop count so a multihop mux grows with multihop legs. rgPort
// disambiguates concurrent rg's by dst_port or src_port (0 auto-picks
// when exactly one is active). Returns the number of legs actually added.
func (v *Visor) GrowMuxRoute(appName string, target, minHops int, rgPort uint16) (int, error) {
	if v.router == nil {
		return 0, errors.New("router not available")
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return 0, err
	}
	return v.router.GrowMuxRoute(desc, target, minHops)
}

// GrowMuxFromPool implements API. Grows the app's tunnel by `legs` additional
// mux legs, built on the routes of the app's STANDBY tunnels to the same exit
// instead of discovered from scratch, with today's route-finder grow as the
// fallback for whatever the pool cannot cover (see pool_legs.go). rgPort
// disambiguates concurrent rg's exactly as AddMuxRoute does. Returns the
// number of legs actually added.
func (v *Visor) GrowMuxFromPool(appName string, legs, minHops int, rgPort uint16) (int, error) {
	if v.router == nil {
		return 0, errors.New("router not available")
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return 0, err
	}
	// The rg is keyed receive-side, so the tunnel's own (local, dialed-from)
	// port is the descriptor's DST port — the value `proxy mux info` prints
	// per rg and `--tunnel` names.
	return v.router.GrowMuxFromPool(desc.DstPort(), legs, minHops)
}

// RemoveMuxRoute implements API. Drops the leg over the given
// transport from the app's active rg; rgPort disambiguates as in
// AddMuxRoute.
func (v *Visor) RemoveMuxRoute(appName string, tpID uuid.UUID, rgPort uint16) error {
	if v.router == nil {
		return errors.New("router not available")
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return err
	}
	return v.router.RemoveMuxRouteByTransport(desc, tpID)
}

// SetMuxDirection implements API. Pins (or releases) the unidirectional
// direction→leg-class mapping on ALL of the app's active directional route
// groups — a proxy session can hold several concurrent rg's (one per SOCKS5
// connection), and pinning only one would leave the others' controllers free
// to diverge. mode is "auto" (release — the flip controller resumes on both
// ends), "default" (initiator sends on the direct leg / download rides the
// multihop mux) or "flipped" (the swapped mapping). Each rg signals the pin to
// its peer over the wire; against an old peer the pin is best-effort
// local-only.
func (v *Visor) SetMuxDirection(appName, mode string) error {
	if v.router == nil {
		return errors.New("router not available")
	}
	var m byte
	switch mode {
	case "auto":
		m = routing.DirectionAuto
	case "default":
		m = routing.DirectionPinDefault
	case "flipped":
		m = routing.DirectionPinFlipped
	default:
		return fmt.Errorf("mode must be 'auto', 'default' or 'flipped', got %q", mode)
	}
	applied, err := v.router.SetMuxDirectionForApp(appName, m)
	if err != nil {
		return err
	}
	v.log.Infof("SetMuxDirection: %s pinned to %q on %d route group(s)", appName, mode, applied)
	return nil
}

// SetMinHops sets min_hops routing config of visor
func (v *Visor) SetMinHops(in uint16) error {
	v.router.SetMinHop(in)
	return v.conf.UpdateMinHops(in)
}

// GetMinHops returns the visor's configured routing.min_hops value.
func (v *Visor) GetMinHops() (uint16, error) {
	if v.conf == nil || v.conf.Routing == nil {
		return 0, nil
	}
	return v.conf.Routing.MinHops, nil
}

// SetCalculateRoutes sets calculate_routes routing config of visor
func (v *Visor) SetCalculateRoutes(enabled bool) error {
	// Update router's local route calculation setting
	v.router.SetForceLocalRoutes(enabled)
	return v.conf.UpdateCalculateRoutes(enabled)
}

// GetCalculateRoutes gets calculate_routes routing config of visor
func (v *Visor) GetCalculateRoutes() (bool, error) {
	return v.conf.GetCalculateRoutes(), nil
}

// AppDirectStreams implements API. Reports the live direct (0-hop) streams the
// AppDirectMux holds for appName, which is where a proxy session goes when the
// dial is shortcut-eligible (min_hops <= 1 and no per-dial --mux). Those
// sessions build no route group by design, so RouteGroupMuxInfo is empty for
// them and every "what route is this using?" surface came up blank on a working
// proxy. Empty appName reports every app's streams.
func (v *Visor) AppDirectStreams(appName string) ([]transport.VStreamInfo, error) {
	if v.appDirectMux == nil {
		return nil, nil
	}
	return v.appDirectMux.StreamInfo(appName), nil
}
