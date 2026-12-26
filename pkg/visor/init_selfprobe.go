// Package visor pkg/visor/init_selfprobe.go c3-vis-core
package visor

import (
	"context"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// selfProbeInterval is how often the visor probes its own dmsg listeners.
const selfProbeInterval = 60 * time.Second

// selfProbeTimeout bounds each individual probe attempt.
const selfProbeTimeout = 10 * time.Second

// selfProbeRecoveryThreshold is the consecutive failed probes before a dmsg reconnect,
// above 1 so one hiccup does not churn sessions.
const selfProbeRecoveryThreshold = 2

// selfProbeRecoveryCooldown is the minimum wait between recovery reconnects, to stop
// thrashing when the fault is on the server.
const selfProbeRecoveryCooldown = 5 * time.Minute

// initSelfProbe dials the visor's own PK when no remote has reached it lately, and after
// repeated failures calls ForceReconnect on all sessions.
func initSelfProbe(ctx context.Context, v *Visor, log *logging.Logger) error {
	dmsgC := v.dmsgC
	if dmsgC == nil {
		return nil
	}

	// Wait for dmsg to be ready before starting probes.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-dmsgC.Ready():
	}

	go selfProbeLoop(ctx, v, dmsgC, log)
	return nil
}

// probeState tracks consecutive-failure counters and the last recovery
// time so we can apply cooldowns.
type probeState struct {
	consecutiveFails map[uint16]int
	lastReconnect    time.Time
}

func selfProbeLoop(ctx context.Context, v *Visor, dmsgC *dmsg.Client, log *logging.Logger) {
	// Give listeners time to start before the first probe.
	select {
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
		return
	}

	state := &probeState{consecutiveFails: make(map[uint16]int)}

	ticker := time.NewTicker(selfProbeInterval)
	defer ticker.Stop()

	lastTick := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			// A real inbound stream since the last tick proves the same path, so skip the probe.
			if dmsgC.InboundSince(lastTick) {
				lastTick = now
				for port := range state.consecutiveFails {
					state.consecutiveFails[port] = 0
				}
				continue
			}
			// Read relay activity before probing, so the probe's own dial does not count.
			relaying := dmsgC.RelayedSince(lastTick)
			lastTick = now
			probeResults := runSelfProbes(ctx, v, dmsgC, log)
			handleProbeResults(dmsgC, state, probeResults, now, relaying, log)
		}
	}
}

// probeReconnector is the part of dmsg.Client that handleProbeResults uses, so tests can
// fake it.
type probeReconnector interface {
	ForceReconnect() int
}

// handleProbeResults counts failures and reconnects past the threshold, unless relaying,
// since ForceReconnect would cut live traffic such as a call. now is for tests.
func handleProbeResults(reconn probeReconnector, state *probeState, results map[uint16]bool, now time.Time, relaying bool, log *logging.Logger) {
	anyFailed := false
	shouldRecover := false
	for port, ok := range results {
		if ok {
			// Recovery — log at INFO if we had been failing.
			if state.consecutiveFails[port] >= selfProbeRecoveryThreshold {
				log.WithField("port", port).
					WithField("prior_failures", state.consecutiveFails[port]).
					Info("Self-probe recovered: dmsg listener reachable again")
			}
			state.consecutiveFails[port] = 0
			continue
		}
		anyFailed = true
		state.consecutiveFails[port]++
		logEntry := log.WithField("port", port).
			WithField("consecutive_failures", state.consecutiveFails[port])
		if state.consecutiveFails[port] >= selfProbeRecoveryThreshold {
			// Persistent failure — trigger recovery if cooldown elapsed.
			if now.Sub(state.lastReconnect) >= selfProbeRecoveryCooldown {
				shouldRecover = true
			} else {
				logEntry = logEntry.WithField("cooldown_remaining",
					(selfProbeRecoveryCooldown - now.Sub(state.lastReconnect)).Round(time.Second))
			}
			logEntry.Warn("Self-probe FAILED: dmsg listener unreachable (persistent)")
		} else {
			logEntry.Warn("Self-probe FAILED: dmsg listener unreachable (transient?)")
		}
	}

	if shouldRecover && relaying {
		log.Warn("Self-probe recovery withheld: dmsg sessions are carrying traffic; not tearing down live streams")
		shouldRecover = false
	}
	if shouldRecover {
		count := reconn.ForceReconnect()
		state.lastReconnect = now
		log.WithField("sessions_closed", count).
			Warn("Self-probe recovery: forced DMSG session reconnect; reconnect loop will re-dial within 15s")
	}

	if !anyFailed && len(results) > 0 {
		log.WithField("ports", len(results)).Debug("Self-probe: all dmsg listeners healthy")
	}
}

// runSelfProbes probes each critical dmsg port and returns a map of port → healthy.
func runSelfProbes(ctx context.Context, _ *Visor, dmsgC *dmsg.Client, _ *logging.Logger) map[uint16]bool {
	results := make(map[uint16]bool)
	myPK := dmsgC.LocalPK()

	// The router closes this untrusted dial on port 136, but its success proves
	// reachability.
	results[skyenv.DmsgAwaitSetupPort] = probeRawDial(ctx, dmsgC, myPK, skyenv.DmsgAwaitSetupPort)

	return results
}

// probeRawDial does a bare DialStream + Close to confirm the listener is alive.
func probeRawDial(ctx context.Context, dmsgC *dmsg.Client, pk cipher.PubKey, port uint16) bool {
	probeCtx, cancel := context.WithTimeout(ctx, selfProbeTimeout)
	defer cancel()
	return dmsgC.Probe(probeCtx, pk, port)
}
