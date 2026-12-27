// Package services pkg/services/run.go c3-vis-appsvc
//
// The errgroup-style supervisor for a parsed services.File.
package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/skycoin/skywire/pkg/logging"
)

// LoadFile reads and parses services.json. It only checks that each block has a "type", and
// the Factory validates the rest.
func LoadFile(path string) (File, error) {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return File{}, fmt.Errorf("services: read %s: %w", path, err)
	}
	return ParseFile(data)
}

// ParseFile parses JSON bytes into a File, for callers that have no file, such as tests.
func ParseFile(data []byte) (File, error) {
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("services: parse: %w", err)
	}
	if len(f.Services) == 0 {
		return File{}, errors.New("services: config has no services")
	}
	return f, nil
}

// Run starts every block's Service and supervises them. It returns nil on cancel or
// SIGINT/SIGTERM, or the first service error after canceling and joining the rest.
func Run(ctx context.Context, file File, master *logging.MasterLogger) error {
	log := master.PackageLogger("services-supervisor")

	// Set this before building, since NewLogger uses it to decide whether a log_level may change
	// the process-global level.
	setHosted(len(file.Services))
	if len(file.Services) > 1 {
		if lvl, ok := sharedLogLevel(log, file); ok {
			logging.SetLevel(lvl)
			log.WithField("level", lvl.String()).
				Info("several services share this process; shared library log level is the quietest any block asked for, each service's own level is independent")
		}
	}
	// Build all services before starting any, so a bad config, PK or URL aborts without a partial
	// startup.
	type built struct {
		block Block
		svc   Service
	}
	svcs := make([]built, 0, len(file.Services))
	for i, b := range file.Services {
		factory, ok := Lookup(b.Type)
		if !ok {
			return fmt.Errorf("services: block #%d (%s): unknown type %q (registered: %v)",
				i, b.Label(), b.Type, RegisteredTypes())
		}
		raw, err := withKeyFile(b.Raw)
		if err != nil {
			return fmt.Errorf("services: block #%d (%s): %w", i, b.Label(), err)
		}
		s, err := factory(raw, master.PackageLogger(b.Label()))
		if err != nil {
			return fmt.Errorf("services: block #%d (%s): build: %w", i, b.Label(), err)
		}
		svcs = append(svcs, built{block: b, svc: s})
	}

	// Every block runs for the life of the process, so each type's service
	// is fixed: the first of its type.
	neighbors := runNeighbors{}
	for _, s := range svcs {
		if _, dup := neighbors[s.block.Type]; !dup {
			neighbors[s.block.Type] = s.svc
		}
	}
	for _, s := range svcs {
		NeighborsSetFor(s.svc, neighbors)
	}

	// Any service error or SIGINT/SIGTERM cancels everyone. The signal goroutine is in the wait
	// group so the process does not exit before it unwinds.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case s := <-sigCh:
			log.WithField("signal", s).Info("received shutdown signal; canceling all services")
			cancel()
		case <-runCtx.Done():
		}
	}()

	// The first error wins, so the operator sees what broke first. Later ones are only logged.
	var (
		firstErrMu sync.Mutex
		firstErr   error
		wg         sync.WaitGroup
	)
	recordErr := func(label string, err error) {
		if err == nil || errors.Is(err, context.Canceled) {
			return
		}
		firstErrMu.Lock()
		defer firstErrMu.Unlock()
		if firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", label, err)
			cancel()
			return
		}
		log.WithError(err).WithField("service", label).
			Warn("service errored after first fatal; ignoring")
	}

	for _, s := range svcs {
		wg.Add(1)
		go func(s built) {
			defer wg.Done()
			label := s.block.Label()
			log.WithField("service", label).WithField("type", s.block.Type).
				Info("starting service")
			err := s.svc.Run(runCtx)
			log.WithField("service", label).
				WithError(err).Info("service exited")
			recordErr(label, err)
		}(s)
	}
	wg.Wait()
	return firstErr
}

// runNeighbors are the services of one `svc run`, by type.
type runNeighbors map[string]Service

// NeighborByType implements Neighbors.
func (n runNeighbors) NeighborByType(svcType string) Service { return n[svcType] }
