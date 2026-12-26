// Package visorinit pkg/visor/visorinit/module.go c3-vis-core
package visorinit

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/skycoin/skywire/pkg/logging"
)

// Hook runs during module initialization with the init context, which carries custom data.
type Hook func(ctx context.Context, log *logging.Logger) error

// Module is a part of the system to initialize, after the modules it depends on.
type Module struct {
	Name    string
	init    Hook
	err     error
	done    chan struct{}
	deps    []*Module
	mux     *sync.Mutex
	started bool
	log     *logging.Logger
}

// DoNothing is an initialization hook that does nothing
var DoNothing Hook = func(_ context.Context, _ *logging.Logger) error {
	return nil
}

// ErrNoInit is returned when module init function is not set
var ErrNoInit = errors.New("module initialization function is not set")

// MakeModule returns a new module with given init function and dependencies
func MakeModule(name string, init Hook, ml *logging.MasterLogger, deps ...*Module) Module {
	done := make(chan struct{})
	mux := new(sync.Mutex)
	return Module{
		Name: name,
		init: init,
		deps: deps,
		done: done,
		mux:  mux,
		log:  ml.PackageLogger(name),
	}
}

// start begins initialization and returns false if it already started or finished.
func (m *Module) start() bool {
	m.mux.Lock()
	defer m.mux.Unlock()
	if m.started || m.isFinished() {
		return false
	}
	m.started = true
	return true
}

// finish module initialization process
func (m *Module) stop() {
	m.mux.Lock()
	defer m.mux.Unlock()
	if m.started && !m.isFinished() {
		close(m.done)
	}
}

func (m *Module) isFinished() bool {
	select {
	case <-m.done:
		return true
	default:
		return false
	}
}

// Wait for the module to be initialized
// return initialization error if any
func (m *Module) Wait(ctx context.Context) error {
	select {
	case <-m.done:
		if m.err != nil {
			return m.err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// InitConcurrent initializes all dependencies recursively and concurrently, blocking until
// they are done.
func (m *Module) InitConcurrent(ctx context.Context) {
	ok := m.start()
	// either init process has been started
	if !ok {
		return
	}
	defer m.stop()
	m.log.Debug("Starting")
	// start init in every dependency
	for _, dep := range m.deps {
		go dep.InitConcurrent(ctx)
	}

	// Wait for every dependency and take on any error, returning at once on cancel.
	for _, dep := range m.deps {
		err := dep.Wait(ctx)
		if err != nil {
			m.err = err
			return
		}
	}
	if m.init == nil {
		m.err = fmt.Errorf("unable to initialize module %s error: %w", m.Name, ErrNoInit)
		return
	}
	// init the module itself
	err := m.init(ctx, m.log)
	if err != nil {
		m.err = fmt.Errorf("initializing module %s returning error: %v", m.Name, err)
		return
	}
	m.log.Debug("Initialized.")
}
