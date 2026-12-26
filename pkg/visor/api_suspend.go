// Package visor pkg/visor/api_suspend.go c3-vis-core
package visor

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"
)

// suspendKeepSrc lists the closeStack entries Suspend keeps, the local CLI RPC surface, so
// Resume can be called.
var suspendKeepSrc = map[string]bool{
	"cli.listener": true,
	"cli.grpc":     true,
}

// Suspended reports whether the visor is currently suspended.
func (v *Visor) Suspended() (bool, error) {
	v.suspendMu.Lock()
	defer v.suspendMu.Unlock()
	return v.suspended, nil
}

// Suspend tears down all networking but keeps local CLI RPC, without stopping the process or
// needing privilege. A second call does nothing.
func (v *Visor) Suspend() error {
	v.suspendMu.Lock()
	defer v.suspendMu.Unlock()
	if v.suspended {
		return nil
	}
	log := v.MasterLogger().PackageLogger("visor:suspend")
	log.Info("Suspending: tearing down all network subsystems, keeping local RPC.")

	// 1. Cancel the network ctx first so goroutines unwind before their listeners close.
	if v.networkCancel != nil {
		v.networkCancel()
	}

	// 2. Walk the close stack in reverse (same LIFO order as Close) and
	//    run every closer except the kept local-RPC entries.
	v.initLock.RLock()
	stack := append([]closer(nil), v.closeStack...)
	v.initLock.RUnlock()
	for _, cl := range slices.Backward(stack) {

		if suspendKeepSrc[cl.src] {
			continue
		}
		v.runCloser("suspend", cl)
	}

	// 3. Under the init lock, keep only kept closers and reset readiness so Resume can re-run
	// init.
	v.initLock.Lock()
	kept := make([]closer, 0, len(v.closeStack))
	for _, cl := range v.closeStack {
		if suspendKeepSrc[cl.src] {
			kept = append(kept, cl)
		}
	}
	v.closeStack = kept

	// Do not nil torn-down subsystem fields. A goroutine still running would panic on nil, but
	// only gets an error from a closed object.

	// Reset each sync.Once with its channel, or Resume will not close it again and readers
	// block.
	v.dmsgHTTPReady = make(chan struct{})
	v.startupComplete = make(chan struct{})
	v.runtimeErrors = make(chan error)
	v.stun.ready = make(chan struct{})
	v.stun.readyOnce = sync.Once{}
	v.dmsgTracker.ready = make(chan struct{})
	v.dmsgTracker.readyOnce = sync.Once{}
	v.initLock.Unlock()

	v.suspended = true
	log.Info("Visor suspended (local RPC still serving on CLIAddr).")
	return nil
}

// Resume re-runs the module graph to bring a suspended visor online. It does nothing on a
// running visor.
func (v *Visor) Resume() error {
	v.suspendMu.Lock()
	defer v.suspendMu.Unlock()
	if !v.suspended {
		return nil
	}
	log := v.MasterLogger().PackageLogger("visor:resume")
	log.Info("Resuming: re-running the module graph.")

	// Rebuild the ctx as NewVisor does, from v.ctx, which still cancels on real shutdown.
	ctx := context.WithValue(v.ctx, visorKey, v)
	ctx = context.WithValue(ctx, runtimeErrsKey, v.runtimeErrors)
	if v.opts.DmsgServer != "" {
		ctx = context.WithValue(ctx, "dmsgServer", v.opts.DmsgServer) //nolint:staticcheck // SA1029: matches dmsg.Client's string key
		if v.opts.DmsgServerAddr != "" {
			ctx = context.WithValue(ctx, "dmsgServerAddr", v.opts.DmsgServerAddr) //nolint:staticcheck // SA1029: matches dmsg.Client's string key
		}
	}
	v.networkCtx, v.networkCancel = context.WithCancel(ctx)
	ctx = v.networkCtx

	mods := registerModules(v.MasterLogger())
	mainModule := mods.vis
	if v.conf.Hypervisor != nil {
		mainModule = mods.hv
	}
	go mods.tm.InitConcurrent(ctx)
	mainModule.InitConcurrent(ctx)
	if err := mainModule.Wait(ctx); err != nil {
		select {
		case <-ctx.Done():
		default:
			log.WithError(err).Error("Resume module init failed.")
		}
		return fmt.Errorf("resume: module init failed: %w", err)
	}
	if err := mods.tm.Wait(ctx); err != nil {
		return fmt.Errorf("resume: transport module init failed: %w", err)
	}
	if !v.processRuntimeErrs() {
		return fmt.Errorf("resume: runtime errors during re-init")
	}
	close(v.startupComplete)
	v.suspended = false
	log.Info("Visor resumed.")
	return nil
}

// runCloser runs a single closeStack entry with the same per-module
// timeout Close uses. phase labels the log scope (e.g. "suspend").
func (v *Visor) runCloser(phase string, cl closer) {
	start := time.Now()
	errCh := make(chan error, 1)
	t := time.NewTimer(moduleShutdownTimeout)
	log := v.MasterLogger().PackageLogger(fmt.Sprintf("visor:%s:%s", phase, cl.src))
	go func(cl closer) {
		// Recover a panicking closer, such as a double close, since Suspend runs on a live process.
		defer func() {
			if r := recover(); r != nil {
				errCh <- fmt.Errorf("panic: %v", r)
			}
		}()
		errCh <- cl.fn()
		close(errCh)
	}(cl)
	select {
	case err := <-errCh:
		t.Stop()
		if err != nil {
			log.WithError(err).WithField("elapsed", time.Since(start)).Warn("Module stopped with unexpected result.")
			return
		}
		log.WithField("elapsed", time.Since(start)).Debug("Module stopped cleanly.")
	case <-t.C:
		log.WithField("elapsed", time.Since(start)).Error("Module timed out.")
	}
}
