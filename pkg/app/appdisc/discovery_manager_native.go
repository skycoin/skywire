// Package appdisc pkg/app/appdisc/discovery_manager_native.go c2-vis-appsvc
//
// The service-discovery updaters, native only because net/http does not compile for
// TinyGo js/wasm. TinyGo gets emptyUpdater.
package appdisc

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// serviceUpdater updates service-discovery entry of locally running App.
type serviceUpdater struct {
	client            *servicedisc.HTTPClient
	log               logging.FieldLogger
	heartbeatInterval time.Duration
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	stopOnce          sync.Once
	// paused makes the heartbeat loop skip Register. The loop stays alive, so a transient
	// drain such as max_transports can be undone.
	paused atomic.Bool
}

// newServiceUpdater creates a new serviceUpdater with heartbeat support.
func newServiceUpdater(log logging.FieldLogger, client *servicedisc.HTTPClient, heartbeatInterval time.Duration) *serviceUpdater {
	if heartbeatInterval <= 0 {
		heartbeatInterval = skyenv.ServiceDiscUpdateInterval
	}
	return &serviceUpdater{
		client:            client,
		log:               log,
		heartbeatInterval: heartbeatInterval,
	}
}

func (u *serviceUpdater) Start() {
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // cancel is stored in u.cancel and called in Stop()
	u.cancel = cancel

	// Register in the background, because it retries for minutes when SD is unreachable and
	// Start runs on the visor init path, which would stall the hypervisor.
	u.wg.Go(func() {
		if err := u.register(ctx); err != nil {
			u.log.WithError(err).Warn("Initial service discovery registration failed; will retry via heartbeat")
		}
	})

	u.wg.Add(1)
	go u.heartbeatLoop(ctx)
}

// register publishes unless paused, and re-checks afterwards. A slow Register that
// succeeds after Pause would undo DeleteEntry, so it is deleted again.
func (u *serviceUpdater) register(ctx context.Context) error {
	if u.paused.Load() {
		return nil
	}
	if err := u.client.Register(ctx); err != nil {
		return err
	}
	if u.paused.Load() {
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := u.client.DeleteEntry(dctx); err != nil {
			u.log.WithError(err).Warn("Failed to delete service entry registered during pause")
		}
	}
	return nil
}

func (u *serviceUpdater) heartbeatLoop(ctx context.Context) {
	defer u.wg.Done()

	ticker := time.NewTicker(u.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if u.paused.Load() {
				// Drained, so the caller wants no SD entry for now. Stay alive so Resume can flip back.
				continue
			}
			if err := u.register(ctx); err != nil {
				u.log.WithError(err).Warn("Failed to send heartbeat to service discovery")
			} else {
				u.log.Debug("Service discovery heartbeat sent successfully")
			}
		}
	}
}

// Pause stops the heartbeat publishing and removes the current SD entry. The loop keeps
// running for Resume. Idempotent.
func (u *serviceUpdater) Pause() {
	if !u.paused.CompareAndSwap(false, true) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := u.client.DeleteEntry(ctx); err != nil {
		u.log.WithError(err).Warn("Failed to delete service entry on pause")
	}
}

// Resume re-registers at once without waiting for the next heartbeat. It is idempotent
// and a no-op after Stop.
func (u *serviceUpdater) Resume() {
	if !u.paused.CompareAndSwap(true, false) {
		return
	}
	if u.cancel == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := u.client.Register(ctx); err != nil {
		u.log.WithError(err).Warn("Re-registration on resume failed; will retry via heartbeat")
	}
}

func (u *serviceUpdater) Stop() {
	u.stopOnce.Do(func() {
		if u.cancel != nil {
			u.cancel()
		}
		u.wg.Wait()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := u.client.DeleteEntry(ctx); err != nil {
			u.log.WithError(err).Warn("Failed to delete service entry")
		}
	})
}

// PublicVisorUpdater wraps a serviceUpdater and watches external STCPR connections and
// the transport count to decide if the visor stays registered.
type PublicVisorUpdater struct {
	inner               *serviceUpdater
	log                 logging.FieldLogger
	registrationTimeout time.Duration
	maxTransports       int
	getTransportCount   func() int // callback to get current transport count

	validated       bool // whether external connection was received
	validatedMu     sync.RWMutex
	externalCh      chan struct{} // receives signal on external STCPR connection
	cancel          context.CancelFunc
	wg              sync.WaitGroup
	stopOnce        sync.Once
	deregisteredFor string // reason for deregistration (empty if still registered)
	// drained is set after inner.Pause() because the count crossed maxTransports. Resume
	// happens below 90% of it, so a transient spike is not a permanent removal.
	drained bool
}

// NewPublicVisorUpdater creates a new public visor updater with validation logic.
func NewPublicVisorUpdater(
	log logging.FieldLogger,
	inner *serviceUpdater,
	registrationTimeout time.Duration,
	maxTransports int,
	getTransportCount func() int,
) *PublicVisorUpdater {
	return &PublicVisorUpdater{
		inner:               inner,
		log:                 log,
		registrationTimeout: registrationTimeout,
		maxTransports:       maxTransports,
		getTransportCount:   getTransportCount,
		externalCh:          make(chan struct{}, 1),
	}
}

// OnExternalSTCPR should be called when an external STCPR connection is received.
// This validates that the visor is reachable from the internet.
func (u *PublicVisorUpdater) OnExternalSTCPR() {
	u.validatedMu.Lock()
	if !u.validated {
		u.validated = true
		u.log.Info("Public visor validated: received external STCPR connection")
	}
	u.validatedMu.Unlock()

	// Non-blocking send to wake up the monitor loop
	select {
	case u.externalCh <- struct{}{}:
	default:
	}
}

// Validated returns whether the visor has received an external connection.
func (u *PublicVisorUpdater) Validated() bool {
	u.validatedMu.RLock()
	defer u.validatedMu.RUnlock()
	return u.validated
}

// Start starts the updater with validation monitoring.
func (u *PublicVisorUpdater) Start() {
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // cancel is stored in u.cancel and called in Stop()
	u.cancel = cancel

	// Start the underlying service updater
	u.inner.Start()

	// Start the validation monitor
	u.wg.Add(1)
	go u.monitorLoop(ctx)
}

func (u *PublicVisorUpdater) monitorLoop(ctx context.Context) {
	defer u.wg.Done()

	var timeoutCh <-chan time.Time
	if u.registrationTimeout > 0 {
		timer := time.NewTimer(u.registrationTimeout)
		defer timer.Stop()
		timeoutCh = timer.C
	}

	// Check transport count periodically
	transportTicker := time.NewTicker(1 * time.Minute)
	defer transportTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-timeoutCh:
			// Registration timeout elapsed
			if !u.Validated() {
				u.log.Warn("Public visor validation timeout: no external STCPR connection received. Deregistering from service discovery.")
				u.deregister("no_external_stcpr")
				return
			}
			// Validated, disable further timeout checks
			timeoutCh = nil

		case <-u.externalCh:
			// External connection received - visor is validated
			// Continue monitoring for max transports

		case <-transportTicker.C:
			// Check transport count, manage drained <-> active state.
			if u.maxTransports > 0 && u.getTransportCount != nil {
				count := u.getTransportCount()
				switch {
				case !u.drained && count >= u.maxTransports:
					u.log.Infof("Public visor reached max transports (%d/%d). Pausing service-discovery registration.", count, u.maxTransports)
					u.inner.Pause()
					u.drained = true
				case u.drained && count < (u.maxTransports*9)/10:
					// Resume only below 90% of the cap, to prevent flapping around maxTransports.
					u.log.Infof("Public visor transport count fell to %d/%d. Resuming service-discovery registration.", count, u.maxTransports)
					u.inner.Resume()
					u.drained = false
				}
			}
		}
	}
}

func (u *PublicVisorUpdater) deregister(reason string) {
	u.deregisteredFor = reason
	u.inner.Stop()
}

// Stop stops the updater.
func (u *PublicVisorUpdater) Stop() {
	u.stopOnce.Do(func() {
		if u.cancel != nil {
			u.cancel()
		}
		u.wg.Wait()

		// Stop inner updater if not already stopped
		if u.deregisteredFor == "" {
			u.inner.Stop()
		}
	})
}
