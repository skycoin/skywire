// Package visor pkg/visor/api_mux_controls.go c3-vis-core
// Dial-time and per-leg routing controls, all in one file. Per-leg ones use the optional
// router.MuxLegController so tinygo routers build without stubs.
package visor

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"

	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
)

// GetRouterDialSettings implements API. Reads the live dial-time knobs.
func (v *Visor) GetRouterDialSettings() (visorapi.RouterDialSettings, error) {
	pks := router.DialPreferPKs()
	out := visorapi.RouterDialSettings{
		UnknownLatencyCostMs: router.DialUnknownLatencyCostMs(),
		UnknownHopPenaltyMs:  router.DialUnknownHopPenaltyMs(),
		TypePriorScale:       router.DialTypePriorScale(),
		ThroughputPriorScale: router.DialThroughputPriorScale(),
		RouteCandidates:      router.DialRouteCandidates(),
		MuxRouteHeadroom:     router.DialMuxRouteHeadroom(),
		ForegroundMux:        router.DialForegroundMux(),
		TunnelLegs:           router.DialTunnelLegs(),
		DeadRouteYoungAgeMs:  router.DeadRouteYoungAge().Milliseconds(),
		WarmPlanTTLMs:        router.WarmPlanTTL().Milliseconds(),
		WarmPlanBucketCap:    router.WarmPlanBucketCap(),
	}
	for _, pk := range pks {
		out.PreferPKs = append(out.PreferPKs, pk.String())
	}
	return out, nil
}

// SetRouterDialSettings implements API, applying non-zero fields. An invalid value is
// reported and earlier settings stay applied.
func (v *Visor) SetRouterDialSettings(s visorapi.RouterDialSettings) error {
	var bad []string
	set := func(ok bool, name string) {
		if !ok {
			bad = append(bad, name)
		}
	}
	if s.UnknownLatencyCostMs > 0 {
		set(router.SetDialUnknownLatencyCostMs(s.UnknownLatencyCostMs), "unknown-latency-cost-ms")
	}
	if s.UnknownHopPenaltyMs > 0 {
		set(router.SetDialUnknownHopPenaltyMs(s.UnknownHopPenaltyMs), "unknown-hop-penalty-ms")
	}
	if s.TypePriorScaleSet {
		set(router.SetDialTypePriorScale(s.TypePriorScale), "dial-type-prior-scale")
	}
	if s.ThroughputPriorScaleSet {
		set(router.SetDialThroughputPriorScale(s.ThroughputPriorScale), "dial-throughput-prior-scale")
	}
	if s.RouteCandidates > 0 {
		set(router.SetDialRouteCandidates(s.RouteCandidates), "dial-candidates")
	}
	if s.MuxRouteHeadroom > 0 {
		set(router.SetDialMuxRouteHeadroom(s.MuxRouteHeadroom), "dial-candidate-headroom")
	}
	if s.ForegroundMux > 0 {
		set(router.SetDialForegroundMux(s.ForegroundMux), "dial-foreground-mux")
	}
	if s.TunnelLegsSet {
		set(router.SetDialTunnelLegs(s.TunnelLegs), "dial-tunnel-legs")
	}
	if s.DeadRouteYoungAgeMs > 0 {
		set(router.SetDeadRouteYoungAge(msDuration(s.DeadRouteYoungAgeMs)), "dead-route-young-age")
	}
	if s.WarmPlanTTLMs > 0 {
		set(router.SetWarmPlanTTL(msDuration(s.WarmPlanTTLMs)), "warm-plan-ttl")
	}
	if s.WarmPlanBucketCap > 0 {
		set(router.SetWarmPlanBucketCap(s.WarmPlanBucketCap), "warm-plan-bucket-cap")
	}
	if s.ClearPreferPKs {
		router.SetDialPreferPKs(nil)
	} else if len(s.PreferPKs) > 0 {
		pks, err := parsePubKeys(s.PreferPKs)
		if err != nil {
			return err
		}
		router.SetDialPreferPKs(pks)
	}
	if len(bad) > 0 {
		return fmt.Errorf("refused (out of range): %v", bad)
	}
	// Scalar settings are persisted as router knobs. The prefer-PK list is not int64, so it
	// stays runtime only.
	if err := v.persistRouterKnobs(); err != nil {
		return err
	}
	v.log.Infof("SetRouterDialSettings: applied")
	return nil
}

// muxLegController returns the router's optional per-leg control capability.
func (v *Visor) muxLegController() (router.MuxLegController, error) {
	if v.router == nil {
		return nil, errors.New("router not available")
	}
	mc, ok := v.router.(router.MuxLegController)
	if !ok {
		return nil, errors.New("this router build does not support per-leg mux controls")
	}
	return mc, nil
}

// SetMuxWeights implements API, pinning per-leg send weights by first-hop transport id.
// rgPort picks among concurrent route groups.
func (v *Visor) SetMuxWeights(appName string, weights map[string]float64, rgPort uint16) (router.MuxWeightsView, error) {
	mc, err := v.muxLegController()
	if err != nil {
		return router.MuxWeightsView{}, err
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return router.MuxWeightsView{}, err
	}
	parsed := make(map[uuid.UUID]float64, len(weights))
	for k, val := range weights {
		id, perr := uuid.Parse(k)
		if perr != nil {
			return router.MuxWeightsView{}, fmt.Errorf("invalid transport id %q: %w", k, perr)
		}
		parsed[id] = val
	}
	return mc.SetMuxExplicitWeights(desc, parsed)
}

// ClearMuxWeights implements API. Releases an explicit weight pin, returning
// the group to the ECF scheduler every mux is built with.
func (v *Visor) ClearMuxWeights(appName string, rgPort uint16) (router.MuxWeightsView, error) {
	mc, err := v.muxLegController()
	if err != nil {
		return router.MuxWeightsView{}, err
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return router.MuxWeightsView{}, err
	}
	return mc.ClearMuxExplicitWeights(desc)
}

// MuxWeights implements API. Reports the group's scheduler mode and, when it is
// the explicit one, the per-leg weights in force.
func (v *Visor) MuxWeights(appName string, rgPort uint16) (router.MuxWeightsView, error) {
	mc, err := v.muxLegController()
	if err != nil {
		return router.MuxWeightsView{}, err
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return router.MuxWeightsView{}, err
	}
	return mc.MuxWeightsFor(desc)
}

// AddMuxRouteForward implements API. AddMuxRoute with the reverse direction
// dropped: the leg adds UPSTREAM send capacity only.
func (v *Visor) AddMuxRouteForward(appName string, fwd, rev []routing.Hop, rgPort uint16) error {
	mc, err := v.muxLegController()
	if err != nil {
		return err
	}
	desc, err := v.findRouteDescForApp(appName, rgPort)
	if err != nil {
		return err
	}
	return mc.AddMuxRouteByHopsForward(desc, fwd, rev)
}

// RehomeTunnelLeg moves a standby tunnel's chain into the active one as a mux leg, and tells
// the app it was consumed, not lost.
func (v *Visor) RehomeTunnelLeg(appName string, targetPort, standbyPort uint16) error {
	mc, err := v.muxLegController()
	if err != nil {
		return err
	}
	if targetPort == 0 || standbyPort == 0 {
		return errors.New("pass both --tunnel <active dst_port> and --from <standby dst_port>")
	}
	if targetPort == standbyPort {
		return errors.New("--tunnel and --from name the same tunnel")
	}
	target, err := v.findRouteDescForApp(appName, targetPort)
	if err != nil {
		return fmt.Errorf("target tunnel: %w", err)
	}
	standby, err := v.findRouteDescForApp(appName, standbyPort)
	if err != nil {
		return fmt.Errorf("standby tunnel: %w", err)
	}
	if err := mc.RehomeStandbyLeg(target, standby); err != nil {
		return err
	}
	if v.procM != nil {
		seq := v.procM.QueueAppOp(appName, appserver.AppOpConsumedTunnel, int64(standbyPort))
		v.log.Infof("RehomeTunnelLeg: :%d adopted the chain of :%d; queued the consumed-tunnel op for %s (op %d)",
			targetPort, standbyPort, appName, seq)
	}
	return nil
}

// RouteGroupMuxNegotiated implements API. Per-group negotiated capabilities and
// the send-window shape in effect.
func (v *Visor) RouteGroupMuxNegotiated(appName string) ([]router.MuxNegotiated, error) {
	mc, err := v.muxLegController()
	if err != nil {
		return nil, err
	}
	return mc.MuxNegotiatedForApp(appName), nil
}

// --- RPC server ---------------------------------------------------------

// GetRouterDialSettings returns the live dial-time router knobs.
func (r *RPC) GetRouterDialSettings(_ *struct{}, out *visorapi.RouterDialSettings) (err error) {
	defer rpcutil.LogCall(r.log, "GetRouterDialSettings", nil)(out, &err)
	*out, err = r.visor.GetRouterDialSettings()
	return err
}

// SetRouterDialSettings applies dial-time router knobs.
func (r *RPC) SetRouterDialSettings(s *visorapi.RouterDialSettings, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetRouterDialSettings", s)(nil, &err)
	return r.visor.SetRouterDialSettings(*s)
}

// SetMuxWeights pins per-leg send weights on an app's route group.
func (r *RPC) SetMuxWeights(in *visorapi.MuxWeightsInput, out *router.MuxWeightsView) (err error) {
	defer rpcutil.LogCall(r.log, "SetMuxWeights", in)(out, &err)
	*out, err = r.visor.SetMuxWeights(in.AppName, in.Weights, in.RGPort)
	return err
}

// ClearMuxWeights releases a per-leg weight pin.
func (r *RPC) ClearMuxWeights(in *visorapi.MuxWeightsInput, out *router.MuxWeightsView) (err error) {
	defer rpcutil.LogCall(r.log, "ClearMuxWeights", in)(out, &err)
	*out, err = r.visor.ClearMuxWeights(in.AppName, in.RGPort)
	return err
}

// MuxWeights reports the per-leg weights and scheduler mode in force.
func (r *RPC) MuxWeights(in *visorapi.MuxWeightsInput, out *router.MuxWeightsView) (err error) {
	defer rpcutil.LogCall(r.log, "MuxWeights", in)(out, &err)
	*out, err = r.visor.MuxWeights(in.AppName, in.RGPort)
	return err
}

// AddMuxRouteForward adds a forward-only leg over the caller-supplied route.
func (r *RPC) AddMuxRouteForward(in *visorapi.MuxRouteInput, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "AddMuxRouteForward", in)(nil, &err)
	return r.visor.AddMuxRouteForward(in.AppName, in.Forward, in.Reverse, in.SrcPort)
}

// RehomeTunnelLeg adopts a standby tunnel's chain into an active one as a leg.
func (r *RPC) RehomeTunnelLeg(in *visorapi.MuxRehomeInput, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "RehomeTunnelLeg", in)(nil, &err)
	return r.visor.RehomeTunnelLeg(in.AppName, in.TargetPort, in.StandbyPort)
}

// RouteGroupMuxNegotiated reports per-group negotiated values.
func (r *RPC) RouteGroupMuxNegotiated(in *string, out *[]router.MuxNegotiated) (err error) {
	defer rpcutil.LogCall(r.log, "RouteGroupMuxNegotiated", in)(out, &err)
	name := ""
	if in != nil {
		name = *in
	}
	*out, err = r.visor.RouteGroupMuxNegotiated(name)
	return err
}

// --- RPC client ---------------------------------------------------------

// --- stubs for the non-visor API implementations ------------------------

func (proxyDefaultAPI) GetRouterDialSettings() (visorapi.RouterDialSettings, error) {
	return visorapi.RouterDialSettings{}, ErrProxyNotSupported
}
func (proxyDefaultAPI) SetRouterDialSettings(visorapi.RouterDialSettings) error {
	return ErrProxyNotSupported
}
func (proxyDefaultAPI) SetMuxWeights(string, map[string]float64, uint16) (router.MuxWeightsView, error) {
	return router.MuxWeightsView{}, ErrProxyNotSupported
}
func (proxyDefaultAPI) ClearMuxWeights(string, uint16) (router.MuxWeightsView, error) {
	return router.MuxWeightsView{}, ErrProxyNotSupported
}
func (proxyDefaultAPI) MuxWeights(string, uint16) (router.MuxWeightsView, error) {
	return router.MuxWeightsView{}, ErrProxyNotSupported
}
func (proxyDefaultAPI) AddMuxRouteForward(string, []routing.Hop, []routing.Hop, uint16) error {
	return ErrProxyNotSupported
}
func (proxyDefaultAPI) RouteGroupMuxNegotiated(string) ([]router.MuxNegotiated, error) {
	return nil, ErrProxyNotSupported
}
func (proxyDefaultAPI) RehomeTunnelLeg(string, uint16, uint16) error { return ErrProxyNotSupported }

// msDuration converts wire milliseconds to a Duration, since JSON callers write plain
// numbers.
func msDuration(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }

// parsePubKeys parses the prefer list and names the first bad entry rather than dropping it.
func parsePubKeys(in []string) ([]cipher.PubKey, error) {
	out := make([]cipher.PubKey, 0, len(in))
	for _, s := range in {
		var pk cipher.PubKey
		if err := pk.Set(s); err != nil {
			return nil, fmt.Errorf("invalid public key %q: %w", s, err)
		}
		out = append(out, pk)
	}
	return out, nil
}
