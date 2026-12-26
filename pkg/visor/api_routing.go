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

// RoutingStats implements API with routing table counters, which soak tests use to detect
// rule and reserved ID leaks.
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

// RouteGroupMuxInfo implements API, returning per-leg counters for appName's route groups.
func (v *Visor) RouteGroupMuxInfo(appName string) ([]visorapi.MuxRouteGroupInfo, error) {
	if v.router == nil {
		return nil, nil
	}
	return muxRouteGroupInfoFrom(v.routeGroupMuxInfoForApp(appName)), nil
}

// AllRouteGroupMuxInfo implements API, returning per-leg counters for every route group.
func (v *Visor) AllRouteGroupMuxInfo() ([]visorapi.MuxRouteGroupInfo, error) {
	if v.router == nil {
		return nil, nil
	}
	return muxRouteGroupInfoFrom(v.router.RouteGroupMuxInfoAll()), nil
}

// muxRouteGroupInfoFrom converts router MuxInfo to the wire shape.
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

// appNamesByPort maps app ports to names. Ports are looked up outside Range, since a pending
// writer between two RLocks deadlocks.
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

// routeGroupMuxInfoForApp returns appName's mux snapshots. Skynet forward groups have no
// tag, so it falls back to the port:N name that `rg ls` shows.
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

// findRouteDescForApp finds appName's route group by tag. port 0 needs exactly one match,
// else it matches SrcPort or DstPort, only DstPort being unique per tunnel.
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
		// Try dst_port first, since it names one tunnel. src_port is for single group callers.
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

// AddMuxRoute implements API, adding a leg over hops shaped like `cli route calc` output.
// rgPort is dst_port or src_port, 0 if only one.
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

// GrowMuxRoute implements API, adding disjoint legs up to target total, each at least
// minHops. It returns how many were added.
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

// GrowMuxFromPool implements API, adding legs from the app's standby tunnel routes (see
// pool_legs.go), else by route finder. It returns how many were added.
func (v *Visor) GrowMuxFromPool(appName string, legs, minHops int, rgPort uint16) (int, error) {
	if v.router == nil {
		return 0, errors.New("router not available")
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return 0, err
	}
	// The route group is keyed receive side, so the tunnel's local port is the DST port.
	return v.router.GrowMuxFromPool(desc.DstPort(), legs, minHops)
}

// RemoveMuxRoute implements API, dropping the leg over tpID. rgPort is as in AddMuxRoute.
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

// SetMuxDirection pins "default" or "flipped", or "auto" releases, on all of the app's
// groups. Old peers get a local-only pin.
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

// AppDirectStreams reports live 0-hop streams, which build no route group so
// RouteGroupMuxInfo misses them. "" means all apps.
func (v *Visor) AppDirectStreams(appName string) ([]transport.VStreamInfo, error) {
	if v.appDirectMux == nil {
		return nil, nil
	}
	return v.appDirectMux.StreamInfo(appName), nil
}
