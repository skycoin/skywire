// Package visor pkg/visor/init_hypervisor_transport.go c3-vis-core
// Upgrades visor to hypervisor traffic off the dmsg relay with a direct transport, once
// the dmsg session is up, trying carriers in preference order and rechecking later.
package visor

import (
	"context"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	// hypervisorTransportInitialBackoff is the first retry delay, which gives ServeRPCClient
	// time for its first dmsg dial.
	hypervisorTransportInitialBackoff = 5 * time.Second
	// hypervisorTransportMaxBackoff caps the failure-path backoff.
	hypervisorTransportMaxBackoff = 5 * time.Minute
	// hypervisorTransportReconcileInterval is the steady-state
	// poll cadence once a fast transport is established.
	hypervisorTransportReconcileInterval = 5 * time.Minute
	// hypervisorTransportProbeTimeout caps the dmsg reachability probe, so slow paths do not
	// delay the next pass.
	hypervisorTransportProbeTimeout = 10 * time.Second
)

// autoUpgradeHypervisorTransport runs in a goroutine per configured
// hypervisor PK. See the package doc for the gating + ordering.
func (v *Visor) autoUpgradeHypervisorTransport(ctx context.Context, hvPK cipher.PubKey, log logging.FieldLogger) {
	backoff := hypervisorTransportInitialBackoff

	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		// The transport manager is normally wired by now, but a nil one would panic.
		if v.tpM == nil {
			backoff = hypervisorTransportInitialBackoff
			continue
		}
		// Walk the whole preference order, since a browser visor has no stcpr or sudph. Re-read
		// each cycle, as it is settable at runtime.
		candidates := directCarrierCandidates(tptypes.PreferenceOrder(), v.tpM.KnownNetwork)
		if len(candidates) == 0 {
			backoff = hypervisorTransportReconcileInterval
			continue
		}

		// Probe over dmsg first, so an unreachable hypervisor costs little.
		if v.dmsgC != nil {
			probeCtx, probeCancel := context.WithTimeout(ctx, hypervisorTransportProbeTimeout)
			reachable := v.dmsgC.Probe(probeCtx, hvPK, skyenv.DmsgAwaitSetupPort)
			probeCancel()
			if !reachable {
				if backoff < hypervisorTransportMaxBackoff {
					backoff *= 2
				}
				continue
			}
		}

		// Already have a fast transport to this hypervisor? Then
		// nothing to do this cycle.
		if v.hasFastTransportTo(hvPK) {
			backoff = hypervisorTransportReconcileInterval
			continue
		}

		// Try each carrier in preference order and stop at the first that works.
		upgraded := false
		for _, t := range candidates {
			if _, err := v.tpM.SaveTransport(ctx, hvPK, t, transport.LabelAutomatic); err == nil {
				log.WithField("type", string(t)).
					WithField("hypervisor_pk", hvPK).
					Info("Upgraded hypervisor transport")
				backoff = hypervisorTransportReconcileInterval
				upgraded = true
				break
			} else if isContextError(err) {
				return
			} else {
				log.WithField("type", string(t)).WithError(err).
					Debug("transport to hypervisor failed; trying next carrier")
			}
		}
		if upgraded {
			continue
		}

		// Every carrier failed — back off and try again later. dmsg
		// session remains the working channel.
		if backoff < hypervisorTransportMaxBackoff {
			backoff *= 2
		}
	}
}

// hasFastTransportTo reports whether any direct transport to remotePK exists, whatever
// its label.
func (v *Visor) hasFastTransportTo(remotePK cipher.PubKey) bool {
	return hasFastTransportTo(v.tpM, remotePK)
}

// directCarrierCandidates filters order to the carriers this visor can open, without
// dmsg. Arguments keep it testable and the policy in tptypes.
func directCarrierCandidates(order []tptypes.Type, known func(tptypes.Type) bool) []tptypes.Type {
	candidates := make([]tptypes.Type, 0, len(order))
	for _, t := range order {
		if t == tptypes.DMSG {
			continue
		}
		if known(t) {
			candidates = append(candidates, t)
		}
	}
	return candidates
}
