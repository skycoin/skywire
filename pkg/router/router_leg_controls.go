// Package router pkg/router/router_leg_controls.go c2-net-routing
//
// Per-leg operator controls, as optional capabilities pkg/visor reaches by type assertion,
// so builds without them still compile.
package router

import (
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/routing"
)

// LegWeight is a leg's first-hop transport and its share of sends. The selector normalizes,
// so {2,1} equals {0.667,0.333}.
type LegWeight struct {
	TransportID string  `json:"transport_id"`
	Weight      float64 `json:"weight"`
}

// MuxWeightsView is a group's scheduler mode and, if explicit, its per-leg weights.
type MuxWeightsView struct {
	DstPort uint16      `json:"dst_port"`
	SrcPort uint16      `json:"src_port"`
	Mode    string      `json:"mode"`
	Weights []LegWeight `json:"weights,omitempty"`
}

// MuxNegotiated shows per group the caps both ends agreed and this end's live window
// settings, so a mid-run change is visible.
type MuxNegotiated struct {
	DstPort uint16 `json:"dst_port"`
	SrcPort uint16 `json:"src_port"`
	Remote  string `json:"remote"`
	// AppName is the dialing app's tag on the group, when it has one.
	AppName string `json:"app_name,omitempty"`
	Legs    int    `json:"legs"`
	// Negotiated capabilities — both ends advertised these.
	MuxEnabled     bool `json:"mux_enabled"`
	SACKEnabled    bool `json:"sack_enabled"`
	HOLRetxEnabled bool `json:"hol_retx_enabled"`
	PerFrameNoise  bool `json:"per_frame_noise"`
	FECEnabled     bool `json:"fec_enabled"`
	Directional    bool `json:"directional"`
	// Scheduler in force, and the explicit weights when it is that mode.
	Distribution    string      `json:"distribution"`
	ExplicitWeights []LegWeight `json:"explicit_weights,omitempty"`
	// Send-window shape in effect (the live router settings this end clamps to).
	EcfMinWindowBytes   int64   `json:"ecf_min_window_bytes"`
	EcfMaxWindowBytes   int64   `json:"ecf_max_window_bytes"`
	EcfWindowMargin     float64 `json:"ecf_window_margin"`
	SendWindowWaitMax   string  `json:"send_window_wait_max"`
	ForwardSpill        bool    `json:"forward_spill"`
	ForwardSwitchMargin float64 `json:"forward_switch_margin"`
	// PerLegWindowBytes is each leg's CURRENT send window, in legs order —
	// the negotiated shape as the scheduler is actually applying it.
	PerLegWindowBytes []float64 `json:"per_leg_window_bytes,omitempty"`
}

// MuxLegController is the optional router capability the visor asserts for the
// per-leg operator controls. Implemented by *router.
type MuxLegController interface {
	SetMuxExplicitWeights(desc routing.RouteDescriptor, weights map[uuid.UUID]float64) (MuxWeightsView, error)
	ClearMuxExplicitWeights(desc routing.RouteDescriptor) (MuxWeightsView, error)
	MuxWeightsFor(desc routing.RouteDescriptor) (MuxWeightsView, error)
	AddMuxRouteByHopsForward(desc routing.RouteDescriptor, fwd, rev []routing.Hop) error
	MuxNegotiatedForApp(appName string) []MuxNegotiated
	// RehomeStandbyLeg moves a standby group's chain into the target as a leg, with no
	// setup-node dial. ErrRehomeUnsupported without CapLegRehome.
	RehomeStandbyLeg(target, standby routing.RouteDescriptor) error
}

var _ MuxLegController = (*router)(nil)

// lookupRouteGroup resolves a descriptor to its live noise route group.
func (r *router) lookupRouteGroup(desc routing.RouteDescriptor) (*NoiseRouteGroup, error) {
	r.mx.Lock()
	nrg, ok := r.rgsNs[desc]
	r.mx.Unlock()
	if !ok || nrg == nil || nrg.rg == nil {
		return nil, fmt.Errorf("no active route group for %s", desc.String())
	}
	if nrg.rg.mux == nil || nrg.rg.mux.tpSelector == nil {
		return nil, errors.New("route group does not have mux enabled")
	}
	return nrg, nil
}

// SetMuxExplicitWeights pins the send spread by first-hop transport. Unnamed legs get 0, a
// minimum share. Unknown legs and all-zero are refused.
func (r *router) SetMuxExplicitWeights(desc routing.RouteDescriptor, weights map[uuid.UUID]float64) (MuxWeightsView, error) {
	nrg, err := r.lookupRouteGroup(desc)
	if err != nil {
		return MuxWeightsView{}, err
	}
	if len(weights) == 0 {
		return MuxWeightsView{}, errors.New("no weights given")
	}

	rg := nrg.rg
	rg.mu.Lock()
	idxOf := make(map[uuid.UUID]int, len(rg.legs))
	w := make([]float64, len(rg.legs))
	for i, lg := range rg.legs {
		tp := lg.tp
		if tp == nil {
			continue
		}
		idxOf[tp.Entry.ID] = i
	}
	rg.mu.Unlock()

	var total float64
	unknown := make([]string, 0, len(weights))
	for id, v := range weights {
		i, ok := idxOf[id]
		if !ok {
			unknown = append(unknown, id.String())
			continue
		}
		if v < 0 {
			return MuxWeightsView{}, fmt.Errorf("weight for %s is negative", id)
		}
		w[i] = v
		total += v
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return MuxWeightsView{}, fmt.Errorf("transport(s) %v are not legs of this route group", unknown)
	}
	if total <= 0 {
		return MuxWeightsView{}, errors.New("weights sum to zero; at least one leg must carry")
	}

	sel := rg.mux.tpSelector
	sel.SetExplicitWeights(w)
	sel.SetMode(WeightModeExplicit)
	rg.mu.Lock()
	sel.Rebuild(rg.legs)
	rg.mu.Unlock()
	r.logger.Infof("SetMuxExplicitWeights: %s now spreads by %d explicit leg weight(s)", desc.String(), len(weights))
	return r.MuxWeightsFor(desc)
}

// ClearMuxExplicitWeights returns the group to ECF. Stored weights are kept for re-pinning.
func (r *router) ClearMuxExplicitWeights(desc routing.RouteDescriptor) (MuxWeightsView, error) {
	nrg, err := r.lookupRouteGroup(desc)
	if err != nil {
		return MuxWeightsView{}, err
	}
	rg := nrg.rg
	rg.mux.tpSelector.SetMode(WeightModeECF)
	rg.mu.Lock()
	rg.mux.tpSelector.Rebuild(rg.legs)
	rg.mu.Unlock()
	r.logger.Infof("ClearMuxExplicitWeights: %s back to ecf", desc.String())
	return r.MuxWeightsFor(desc)
}

// MuxWeightsFor reports the group's current scheduler mode and, when it is the
// explicit one, the per-leg weights in force.
func (r *router) MuxWeightsFor(desc routing.RouteDescriptor) (MuxWeightsView, error) {
	nrg, err := r.lookupRouteGroup(desc)
	if err != nil {
		return MuxWeightsView{}, err
	}
	rg := nrg.rg
	out := MuxWeightsView{
		DstPort: uint16(desc.DstPort()), //nolint:gosec // routing.Port is uint16
		SrcPort: uint16(desc.SrcPort()), //nolint:gosec // routing.Port is uint16
		Mode:    rg.mux.distributionMode().String(),
	}
	out.Weights = legWeightsOf(rg)
	return out, nil
}

// legWeightsOf pairs the selector's explicit weight slice (leg index order)
// with each leg's first-hop transport id. Nil when no weights are installed.
func legWeightsOf(rg *RouteGroup) []LegWeight {
	if rg == nil || rg.mux == nil || rg.mux.tpSelector == nil {
		return nil
	}
	w := rg.mux.tpSelector.ExplicitWeights()
	if len(w) == 0 {
		return nil
	}
	rg.mu.Lock()
	defer rg.mu.Unlock()
	out := make([]LegWeight, 0, len(rg.legs))
	for i, lg := range rg.legs {
		tp := lg.tp
		if tp == nil || i >= len(w) {
			continue
		}
		out = append(out, LegWeight{TransportID: tp.Entry.ID.String(), Weight: w[i]})
	}
	return out
}

// AddMuxRouteByHopsForward adds a forward-only leg, upload capacity with no reverse rule.
// To undo, remove the leg and re-add it.
func (r *router) AddMuxRouteByHopsForward(desc routing.RouteDescriptor, fwd, rev []routing.Hop) error {
	return r.addMuxRouteByHops(desc, fwd, rev, false)
}

// MuxNegotiatedForApp returns the negotiated view of every live route group
// belonging to appName — what the two ends agreed and what this end is applying.
func (r *router) MuxNegotiatedForApp(appName string) []MuxNegotiated {
	infos := r.RouteGroupMuxInfoForApp(appName)
	out := make([]MuxNegotiated, 0, len(infos))
	for _, info := range infos {
		n := MuxNegotiated{
			DstPort:             uint16(info.Desc.DstPort()), //nolint:gosec // routing.Port is uint16
			SrcPort:             uint16(info.Desc.SrcPort()), //nolint:gosec // routing.Port is uint16
			Remote:              info.FarEndPK.String(),
			AppName:             appName,
			Legs:                len(info.Legs),
			MuxEnabled:          info.MuxEnabled,
			SACKEnabled:         info.SACKEnabled,
			HOLRetxEnabled:      info.HOLRetxEnabled,
			PerFrameNoise:       info.PerFrameNoise,
			FECEnabled:          info.FECEnabled,
			Directional:         info.Directional,
			Distribution:        info.Distribution,
			EcfMinWindowBytes:   EcfMinWindowBytes(),
			EcfMaxWindowBytes:   EcfMaxWindowBytes(),
			EcfWindowMargin:     EcfWindowMargin(),
			SendWindowWaitMax:   SendWindowWaitMax().String(),
			ForwardSpill:        ForwardSpill(),
			ForwardSwitchMargin: ForwardSwitchMargin(),
		}
		for _, leg := range info.Legs {
			n.PerLegWindowBytes = append(n.PerLegWindowBytes, leg.WindowBytes)
		}
		if v, err := r.MuxWeightsFor(info.Desc); err == nil {
			n.ExplicitWeights = v.Weights
		}
		out = append(out, n)
	}
	return out
}
