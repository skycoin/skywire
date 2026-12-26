// Package visor pkg/visor/api_transport.go c3-vis-core
// api_transport.go contains transport management API methods.
package visor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/policy/preset"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// GetRouterSettings returns the four router knobs. MinHops and MuxRoutes survive restarts,
// and only MinHops (MINHOPS) survives a config regen.
func (v *Visor) GetRouterSettings() (visorapi.RouterSettings, error) {
	if v.router == nil {
		return visorapi.RouterSettings{}, errors.New("router not available")
	}
	hops, err := v.GetMinHops()
	if err != nil {
		return visorapi.RouterSettings{}, err
	}
	order := types.PreferenceOrder()
	preference := make([]string, 0, len(order))
	for _, t := range order {
		preference = append(preference, string(t))
	}
	fec := v.router.GetMuxFEC()
	sbdDemote := router.SBDDemote()
	forwardSpill := router.ForwardSpill()
	return visorapi.RouterSettings{
		ForceLocalRoutes:    v.router.GetForceLocalRoutes(),
		ExistingTPOnly:      v.router.GetExistingTPOnly(),
		MinHops:             hops,
		TransportPreference: preference,
		EcfMaxWindowBytes:   router.EcfMaxWindowBytes(),
		EcfMinWindowBytes:   router.EcfMinWindowBytes(),
		EcfWindowMargin:     router.EcfWindowMargin(),
		SendWindowWaitMax:   router.SendWindowWaitMax(),
		LegParkMinHold:      router.LegParkMinHold(),
		DeadRouteHold:       router.DeadRouteHold(),
		DeadRouteHoldMax:    router.DeadRouteHoldMax(),
		SBDMinSamples:       router.SBDMinSamples(),
		SBDSampleInterval:   router.SBDSampleInterval(),
		SBDTrialWindow:      router.SBDTrialWindow(),
		SBDTrialLoss:        router.SBDTrialLoss(),
		SBDBackoff:          router.SBDBackoff(),
		SBDMinEvidenceRate:  router.SBDMinEvidenceRate(),
		SBDDemote:           &sbdDemote,
		ForwardSpill:        &forwardSpill,
		ForwardSwitchMargin: router.ForwardSwitchMargin(),
		LegStarveRatio:      router.LegStarveRatio(),
		LegProbeBytes:       router.LegProbeBytes(),
		MuxFEC:              &fec,
		Knobs:               knobMap(),
		KnobState:           v.knobState(),
		AppKnobs:            routersettings.AppOverrides(),
	}, nil
}

// knobMap is every knob's live value in `route settings k=v` form, so a saved map restores
// the visor exactly.
func knobMap() map[string]string {
	out := map[string]string{}
	for _, e := range routersettings.Snapshot() {
		out[e.Name] = e.Formatted
	}
	return out
}

// knobState pairs each knob's live value with the configured one, showing what is persisted.
func (v *Visor) knobState() []visorapi.RouterKnob {
	var persisted map[string]string
	if v.conf != nil && v.conf.Routing != nil {
		persisted = v.conf.Routing.RouterSettings
	}
	snap := routersettings.Snapshot()
	out := make([]visorapi.RouterKnob, 0, len(snap))
	for _, e := range snap {
		out = append(out, visorapi.RouterKnob{
			Name:      e.Name,
			Kind:      string(e.Kind),
			Value:     e.Formatted,
			Default:   e.DefaultStr,
			Set:       e.Set,
			Persisted: persisted[e.Name],
			Doc:       e.Doc,
		})
	}
	return out
}

// SetRouterSettings applies each field with its own setter. An error can leave it partly
// applied, so the UI should re-fetch.
func (v *Visor) SetRouterSettings(s visorapi.RouterSettings) error {
	if v.router == nil {
		return errors.New("router not available")
	}
	if err := v.SetForceLocalRoutes(s.ForceLocalRoutes); err != nil {
		return err
	}
	if err := v.SetExistingTPOnly(s.ExistingTPOnly); err != nil {
		return err
	}
	if err := v.SetMinHops(s.MinHops); err != nil {
		return err
	}
	if s.TransportPreference != nil {
		if err := v.SetTransportPreference(s.TransportPreference); err != nil {
			return err
		}
	}
	// The mux knobs: zero means "leave it", so a caller that sends only the
	// four original fields changes nothing here.
	for _, k := range []struct {
		name string
		zero bool
		ok   func() bool
	}{
		{"ecf_max_window_bytes", s.EcfMaxWindowBytes == 0, func() bool { return router.SetEcfMaxWindowBytes(s.EcfMaxWindowBytes) }},
		{"ecf_min_window_bytes", s.EcfMinWindowBytes == 0, func() bool { return router.SetEcfMinWindowBytes(s.EcfMinWindowBytes) }},
		{"ecf_window_margin", s.EcfWindowMargin == 0, func() bool { return router.SetEcfWindowMargin(s.EcfWindowMargin) }},
		{"send_window_wait_max", s.SendWindowWaitMax == 0, func() bool { return router.SetSendWindowWaitMax(s.SendWindowWaitMax) }},
		{"leg_park_min_hold", s.LegParkMinHold == 0, func() bool { return router.SetLegParkMinHold(s.LegParkMinHold) }},
		{"dead_route_hold", s.DeadRouteHold == 0, func() bool { return router.SetDeadRouteHold(s.DeadRouteHold) }},
		{"dead_route_hold_max", s.DeadRouteHoldMax == 0, func() bool { return router.SetDeadRouteHoldMax(s.DeadRouteHoldMax) }},
		{"sbd_min_samples", s.SBDMinSamples == 0, func() bool { return router.SetSBDMinSamples(s.SBDMinSamples) }},
		{"sbd_sample_interval", s.SBDSampleInterval == 0, func() bool { return router.SetSBDSampleInterval(s.SBDSampleInterval) }},
		{"sbd_trial_window", s.SBDTrialWindow == 0, func() bool { return router.SetSBDTrialWindow(s.SBDTrialWindow) }},
		{"sbd_trial_loss", s.SBDTrialLoss == 0, func() bool { return router.SetSBDTrialLoss(s.SBDTrialLoss) }},
		{"sbd_backoff", s.SBDBackoff == 0, func() bool { return router.SetSBDBackoff(s.SBDBackoff) }},
		{"sbd_min_evidence_rate", s.SBDMinEvidenceRate == 0, func() bool { return router.SetSBDMinEvidenceRate(s.SBDMinEvidenceRate) }},
		{"forward_switch_margin", s.ForwardSwitchMargin == 0, func() bool { return router.SetForwardSwitchMargin(s.ForwardSwitchMargin) }},
		{"leg_starve_ratio", s.LegStarveRatio == 0, func() bool { return router.SetLegStarveRatio(s.LegStarveRatio) }},
		{"leg_probe_bytes", s.LegProbeBytes == 0, func() bool { return router.SetLegProbeBytes(s.LegProbeBytes) }},
	} {
		if k.zero {
			continue
		}
		if !k.ok() {
			return fmt.Errorf("%s must be positive", k.name)
		}
	}
	if s.SBDDemote != nil {
		router.SetSBDDemote(*s.SBDDemote)
	}
	if s.ForwardSpill != nil {
		router.SetForwardSpill(*s.ForwardSpill)
	}
	if s.MuxFEC != nil {
		v.router.SetMuxFEC(*s.MuxFEC)
		v.conf.Routing.MuxFEC = *s.MuxFEC
		if err := v.conf.Flush(); err != nil {
			return err
		}
	}
	// The catalog half: a reset first (so `--reset k=v` means "defaults, then
	// these"), then the partial map, then one flush of both persistence maps.
	if !s.KnobReset && len(s.Knobs) == 0 {
		return nil
	}
	if s.KnobReset {
		routersettings.ResetApp(s.KnobApp) // "" resets everything, including app overrides
	}
	if len(s.Knobs) > 0 {
		if err := routersettings.ApplyApp(s.KnobApp, s.Knobs); err != nil {
			return err
		}
	}
	return v.persistRouterKnobs()
}

// persistRouterKnobs saves only explicitly set knobs and per-app overrides, so others still
// follow the binary's default.
func (v *Visor) persistRouterKnobs() error {
	if v.conf == nil || v.conf.Routing == nil {
		return nil
	}
	over := routersettings.Overrides()
	apps := routersettings.AppOverrides()
	if len(over) == 0 {
		over = nil
	}
	if len(apps) == 0 {
		apps = nil
	}
	v.conf.Routing.RouterSettings = over
	v.conf.Routing.RouterAppSettings = apps
	return v.conf.Flush()
}

// SetTransportPreference saves the transport priority order, empty meaning default. Unknown
// types are refused, and a config regen drops it.
func (v *Visor) SetTransportPreference(order []string) error {
	parsed := types.ParsePreferenceOrder(order)
	if len(parsed) != len(order) {
		return fmt.Errorf("unknown transport type in preference order %v (known: %v)",
			order, types.Known())
	}
	types.SetPreferenceOrder(parsed)
	v.conf.Routing.TransportPreference = order
	if err := v.conf.Flush(); err != nil {
		v.log.WithError(err).Warn("Failed to persist transport_preference to config")
	}
	v.log.Infof("SetTransportPreference: %v", order)
	return nil
}

// SetExistingTPOnly implements API.
// Sets whether to only use existing transports for routing (no new transport creation).
func (v *Visor) SetExistingTPOnly(enabled bool) error {
	if v.router == nil {
		return errors.New("router not available")
	}
	v.router.SetExistingTPOnly(enabled)
	v.log.Infof("SetExistingTPOnly: %v", enabled)
	return nil
}

// SetForceLocalRoutes implements API.
// Sets whether to skip the route finder and use local route calculation.
func (v *Visor) SetForceLocalRoutes(enabled bool) error {
	if v.router == nil {
		return errors.New("router not available")
	}
	v.router.SetForceLocalRoutes(enabled)
	v.log.Infof("SetForceLocalRoutes: %v", enabled)
	return nil
}

// SetMuxMode implements API. The mux weight mode is runtime only and lost on restart.
func (v *Visor) SetMuxMode(mode string) error {
	if v.router == nil {
		return errors.New("router not available")
	}
	var m router.WeightMode
	switch mode {
	case "auto":
		m = router.WeightModeAuto
	case "equal":
		m = router.WeightModeEqual
	case "capacity":
		m = router.WeightModeCapacity
	case "ecf":
		m = router.WeightModeECF
	case "otias":
		m = router.WeightModeOTIAS
	case "stms":
		m = router.WeightModeSTMS
	default:
		return fmt.Errorf("unknown mux mode %q (use \"auto\", \"equal\", \"capacity\", \"ecf\", \"otias\", or \"stms\")", mode)
	}
	v.router.SetMuxMode(m)
	v.log.Infof("SetMuxMode: %v", mode)
	return nil
}

// SetMuxCap implements API, setting the adaptive mux width ceiling live, for wasm presets
// too (#4325).
func (v *Visor) SetMuxCap(n int) error {
	applied := preset.SetAdaptCap(n)
	v.log.Infof("SetMuxCap: requested %d, applied %d (clamped to [1, standby])", n, applied)
	return nil
}

// SetMuxWidth implements API, setting the idle floor of active download width, clamped to
// [1, cap].
func (v *Visor) SetMuxWidth(n int) error {
	applied := preset.SetAdaptRevActive(n)
	v.log.Infof("SetMuxWidth: requested %d, applied %d (clamped to [1, cap])", n, applied)
	return nil
}

// SetMuxStandby implements API, setting the warm spare leg pool, at least 1. It pulls cap
// and width down if needed.
func (v *Visor) SetMuxStandby(n int) error {
	applied := preset.SetAdaptStandbyMax(n)
	v.log.Infof("SetMuxStandby: requested %d, applied %d", n, applied)
	return nil
}

// TransportTypes implements API.
func (v *Visor) TransportTypes() ([]string, error) {
	var tps []string
	if v.tpM == nil {
		return tps, ErrTrpMangerNotAvailable
	}
	for _, netType := range v.tpM.Networks() {
		tps = append(tps, string(netType))
	}
	return tps, nil
}

// Transports implements API.
func (v *Visor) Transports(typeFilters []string, pks []cipher.PubKey, logs bool) ([]*visorapi.TransportSummary, error) {
	var result []*visorapi.TransportSummary

	typeIncluded := func(tType types.Type) bool {
		if typeFilters != nil {
			return slices.Contains(typeFilters, string(tType))
		}
		return true
	}
	pkIncluded := func(localPK, remotePK cipher.PubKey) bool {
		if pks != nil {
			for _, fpk := range pks {
				if localPK == fpk || remotePK == fpk {
					return true
				}
			}
			return false
		}
		return true
	}
	if v.tpM != nil {
		v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
			if typeIncluded(tp.Type()) && pkIncluded(v.tpM.Local(), tp.Remote()) {
				result = append(result, newTransportSummary(v.tpM, tp, logs, v.router.SetupIsTrusted(tp.Remote())))
			}
			return true
		})
	}

	return result, nil
}

// Transport implements API.
func (v *Visor) Transport(tid uuid.UUID) (*visorapi.TransportSummary, error) {
	tp := v.tpM.Transport(tid)
	if tp == nil {
		return nil, ErrNotFound
	}

	return newTransportSummary(v.tpM, tp, true, v.router.SetupIsTrusted(tp.Remote())), nil
}

// AddTransport implements API.
func (v *Visor) AddTransport(remote cipher.PubKey, tpType string, timeout time.Duration, label string, noRegister bool, _ bool) (*visorapi.TransportSummary, error) {
	if v.tpM == nil {
		return nil, ErrTrpMangerNotAvailable
	}

	// A transport added by hand dials what the address resolver says now, not
	// a card or feed answer that a restart of the peer has made stale.
	ctx := addrresolver.AskResolver(context.Background())

	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Second*20)
		defer cancel()
	}

	// Determine label - default to skycoin, use user if explicitly requested
	tpLabel := transport.LabelSkycoin
	if label == string(transport.LabelUser) {
		tpLabel = transport.LabelUser
	}

	// noRegister only valid for user-labeled transports
	if noRegister && tpLabel != transport.LabelUser {
		return nil, fmt.Errorf("--no-register flag is only valid for user-labeled transports")
	}

	// Accept the legacy "quic"/"squic" wire names as well as the canonical "squicr".
	netType := types.NormalizeType(types.Type(tpType))

	v.log.Debugf("Saving transport to %v via %v with label %s", remote, netType, tpLabel)

	opts := transport.SaveTransportOptions{
		NoRegister: noRegister,
	}

	tp, err := v.tpM.SaveTransportWithOptions(ctx, remote, netType, tpLabel, opts)
	if err != nil {
		return nil, err
	}

	v.log.Debugf("Saved transport to %v via %v, label %s", remote, tpType, tp.Entry.Label)

	return newTransportSummary(v.tpM, tp, false, v.router.SetupIsTrusted(tp.Remote())), nil
}

// SetSTCPAddr injects an STCP PK table entry at runtime, mapping a public key to a TCP address.
// This allows creating STCP transports to visors not preconfigured in the STCP config.
func (v *Visor) SetSTCPAddr(pk cipher.PubKey, addr string) error {
	if v.stcpTable == nil {
		return fmt.Errorf("STCP is not configured on this visor")
	}
	v.stcpTable.SetAddr(pk, addr)
	v.log.Infof("Set STCP address for %s -> %s", pk, addr)
	return nil
}

// RemoveTransport implements API.
func (v *Visor) RemoveTransport(tid uuid.UUID) error {
	v.tpM.DeleteTransport(tid)
	return nil
}

// RemoveAllTransports implements API
func (v *Visor) RemoveAllTransports() error {
	v.tpM.DeleteAllTransports()
	return nil
}

// GetTransportLatencyByRemotePK returns the direct transport's average RTT in ms, or 0 so
// the caller pings live. It is O(N).
func (v *Visor) GetTransportLatencyByRemotePK(remotePK cipher.PubKey) float64 {
	var latency float64
	v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp.Remote() == remotePK {
			latency = tp.GetLatency()
			return false // stop walk
		}
		return true
	})
	return latency
}

// DiscoverTransportsByPK implements API.
func (v *Visor) DiscoverTransportsByPK(pk cipher.PubKey) ([]*transport.Entry, error) {
	tpD := v.tpDiscClient()

	entries, err := tpD.GetTransportsByEdge(context.Background(), pk)
	if err != nil {
		return nil, err
	}

	return entries, nil
}

// DiscoverTransportByID implements API.
func (v *Visor) DiscoverTransportByID(id uuid.UUID) (*transport.Entry, error) {
	tpD := v.tpDiscClient()

	entry, err := tpD.GetTransportByID(context.Background(), id)
	if err != nil {
		return nil, err
	}

	return entry, nil
}

// GetTransportLogs implements API, returning per transport and UTC day byte deltas for the
// last days days, with day-start Unix timestamps.
func (v *Visor) GetTransportLogs(days int) ([]visorapi.TransportLogEntry, error) {
	if days <= 0 {
		return nil, nil
	}
	if v.statsTracker == nil {
		return nil, errors.New("stats store not available (stats subsystem disabled or not yet initialized)")
	}

	records, err := v.statsTracker.Store().AllTransportRecords()
	if err != nil {
		return nil, fmt.Errorf("read stats store: %w", err)
	}

	// Lexical comparison works since dates are YYYY-MM-DD.
	cutoff := time.Now().UTC().AddDate(0, 0, -(days - 1)).Format("2006-01-02")

	var out []visorapi.TransportLogEntry
	for _, rec := range records {
		for _, d := range rec.Daily {
			if d.Date < cutoff {
				continue
			}
			ts, perr := time.Parse("2006-01-02", d.Date)
			if perr != nil {
				continue
			}
			out = append(out, visorapi.TransportLogEntry{
				TpID:      rec.ID,
				RecvBytes: d.RecvBytes,
				SentBytes: d.SentBytes,
				Timestamp: ts.Unix(),
			})
		}
	}
	return out, nil
}

// SetPersistentTransports replaces persistent_transports in the manager and config. A config
// regen drops it.
func (v *Visor) SetPersistentTransports(pTps []transport.PersistentTransports) error {
	v.tpM.SetPTpsCache(pTps)
	return v.conf.UpdatePersistentTransports(pTps)
}

// GetPersistentTransports returns the visor's configured persistent_transports.
func (v *Visor) GetPersistentTransports() ([]transport.PersistentTransports, error) {
	return v.conf.GetPersistentTransports()
}
