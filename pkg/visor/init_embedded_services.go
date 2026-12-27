// Package visor pkg/visor/init_embedded_services.go c3-vis-core
// Deployment services inside the visor, mounted by path on the dmsg HTTP port under the
// visor's key. Callers' keys come from RemoteAddr, so access rules hold.
package visor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/deployment/charts"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/services"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func initEmbeddedServices(ctx context.Context, v *Visor, log *logging.Logger) error {
	svcs := v.embeddedServices()
	if len(svcs) == 0 {
		return nil
	}
	host := services.Host{
		DmsgClient: v.dmsgC,
		PK:         v.conf.PK,
		SK:         v.conf.SK,
		DmsgAddr:   fmt.Sprintf("%s:%d", v.conf.PK.Hex(), visorconfig.DmsgHTTPPort),
		CXO:        visorCXOHost{v},
	}
	if addr := v.conf.DeploymentStatusAddr; addr != "" {
		log.WithField("addr", addr).Info("Serving the deployment status page")
		go func() {
			bd := v.statusBoard()
			if err := charts.Serve(ctx, addr, bd, charts.Extra{Path: "/", Handler: bd.Extras()}); err != nil {
				log.WithError(err).Error("deployment status listener failed")
			}
		}()
	}
	for _, es := range svcs {
		if es.err != nil {
			return fmt.Errorf("embedded services: %w", es.err)
		}
		if es.standalone {
			continue // started by initOwnKeyServices
		}
		if v.dmsgHTTPMux == nil {
			return fmt.Errorf("embedded services: dmsg HTTP mux not initialized")
		}
		host.Log = es.log
		handler, err := es.svc.Embed(ctx, host)
		if err != nil {
			es.mu.Lock()
			es.startErr = fmt.Errorf("start: %w", err)
			es.mu.Unlock()
			return fmt.Errorf("embedded services: %s: start: %w", es.label, err)
		}
		services.Mount(v.dmsgHTTPMux, es.prefix, handler)
		es.mu.Lock()
		es.running = true
		es.mu.Unlock()
		log.WithField("service", es.label).WithField("type", es.block.Type).
			WithField("addr", fmt.Sprintf("dmsg://%s%s", host.DmsgAddr, es.prefix)).
			Info("Embedded service mounted")

		// Also serve a block's plain-HTTP addr, without the prefix, for a transition.
		if addr := blockAddr(es.block); addr != "" {
			if err := servePlainHTTP(ctx, addr, handler, es.log); err != nil {
				return fmt.Errorf("embedded services: %s: listen on %s: %w", es.label, addr, err)
			}
		}
	}
	return nil
}

// blockAddr returns the block's plain-HTTP "addr", or "".
func blockAddr(b services.Block) string {
	var probe struct {
		Addr string `json:"addr,omitempty"`
	}
	_ = json.Unmarshal(b.Raw, &probe) //nolint:errcheck // Raw already parsed by the factory
	return probe.Addr
}

// servePlainHTTP serves handler on addr until ctx ends.
func servePlainHTTP(ctx context.Context, addr string, handler http.Handler, log *logging.Logger) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		ErrorLog:          logging.NewStdLogger(log),
		Handler:           handler,
		ReadHeaderTimeout: skyenv.HTTPReadHeaderTimeout,
	}
	go func() {
		if err := srv.Serve(lis); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.WithError(err).Warn("Embedded service plain-HTTP listener exited")
		}
	}()
	go func() { //nolint:gosec // G118: the shutdown runs after ctx has ended, so it cannot use it
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx) //nolint:errcheck
	}()
	log.WithField("addr", lis.Addr().String()).Info("Embedded service also served on plain HTTP")
	return nil
}

// Restart pacing for an own-key service that stopped on its own. Variables
// so tests can shorten them.
var (
	ownKeyMinBackoff = 5 * time.Second
	ownKeyMaxBackoff = 5 * time.Minute
	// ownKeySteadyRun resets the backoff: a run this long was not a crash loop.
	ownKeySteadyRun = 10 * time.Minute
)

// runOwnKeyService runs an own-key service until ctx ends, rebuilding it after each stop
// so its failure never takes the visor down.
func (v *Visor) runOwnKeyService(ctx context.Context, es *embeddedService) {
	backoff := ownKeyMinBackoff
	for {
		es.mu.Lock()
		stopped := es.stopped
		es.mu.Unlock()
		if stopped {
			select {
			case <-ctx.Done():
				return
			case <-es.wake:
			}
			continue
		}
		start := time.Now()
		runCtx, cancel := context.WithCancel(ctx)
		svc, err := es.factory(es.ownRaw, es.log)
		if err == nil {
			services.NeighborsSetFor(svc, visorNeighbors{v})
			es.mu.Lock()
			es.running, es.startErr, es.current, es.cancel = true, nil, svc, cancel
			if es.stopped { // asked while the service was built
				cancel()
			}
			es.mu.Unlock()
			es.log.WithField("pk", es.ownPK).Info("Embedded service started on its own")
			v.hostService(es)
			err = svc.Run(runCtx)
			v.unhostService(es.ownPK)
		}
		cancel()
		es.mu.Lock()
		es.running, es.current, es.cancel = false, nil, nil
		if err != nil {
			es.startErr = err
		}
		restartNow, stopped := es.restartNow, es.stopped
		es.restartNow = false
		es.mu.Unlock()
		switch {
		case ctx.Err() != nil:
			return
		case restartNow:
			es.log.Info("Embedded service restarted by the operator")
			backoff = ownKeyMinBackoff
			continue
		case stopped:
			es.log.Info("Embedded service stopped by the operator")
			continue
		}
		if time.Since(start) > ownKeySteadyRun {
			backoff = ownKeyMinBackoff
		}
		es.log.WithError(err).WithField("retry_in", backoff).Warn("Embedded service stopped; starting it again")
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		case <-es.wake:
		}
		es.mu.Lock()
		es.restarts++
		es.mu.Unlock()
		backoff = min(backoff*2, ownKeyMaxBackoff)
	}
}

// EmbeddedServiceControl stops, starts or restarts a service. Only own-key services run
// apart from the visor.
func (v *Visor) EmbeddedServiceControl(name, action string) error {
	var es *embeddedService
	for _, s := range v.embeddedServices() {
		if s.block.Label() == name || s.block.Name == name {
			es = s
			break
		}
	}
	if es == nil {
		return fmt.Errorf("no embedded service named %q", name)
	}
	if !es.standalone {
		return fmt.Errorf("%s is mounted on the visor and runs with it; give it a key of its own to control it apart", name)
	}
	es.mu.Lock()
	defer es.mu.Unlock()
	switch action {
	case "stop":
		es.stopped = true
	case "start":
		if !es.stopped {
			return nil
		}
		es.stopped = false
	case "restart":
		es.stopped, es.restartNow = false, es.cancel != nil
	default:
		return fmt.Errorf("unknown action %q: want stop, start or restart", action)
	}
	if es.cancel != nil {
		es.cancel()
	}
	select {
	case es.wake <- struct{}{}:
	default:
	}
	return nil
}

// initOwnKeyServices has no dependencies, because visor modules may need these services,
// such as the address resolver, before they finish.
func initOwnKeyServices(ctx context.Context, v *Visor, _ *logging.Logger) error {
	for _, es := range v.embeddedServices() {
		// A block that failed to build, such as one of an unknown type, is
		// never standalone, so check it first or it would be skipped silently.
		if es.err != nil {
			return fmt.Errorf("embedded services: %w", es.err)
		}
		if !es.standalone {
			continue
		}
		// A resume comes here again. The runner of before ends with the context of before.
		ended := make(chan struct{})
		es.mu.Lock()
		before := es.ended
		es.ended = ended
		es.mu.Unlock()
		go func() {
			defer close(ended)
			if before != nil {
				<-before
			}
			if ctx.Err() == nil {
				v.runOwnKeyService(ctx, es)
			}
		}()
	}
	return nil
}
