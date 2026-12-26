// Package policy pkg/router/policy/loader.go c2-net-routing
//
// Turns the config field (a "@file" path or inline script) into an Evaluator, with hot
// reload.
package policy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/skycoin/skywire/pkg/router/policy/presets"
)

// Engine is what the Hook needs from a policy backend, implemented by both the Starlark and
// WASM Loaders.
type Engine interface {
	Decide(ctx context.Context, rctx RoutingContext, candidates []Candidate) (RouteSpec, error)
	OnLegChange(ctx context.Context, rctx RoutingContext, legs []LegInfo, change LegChange) (RouteSpec, error)
	OnTick(ctx context.Context, rctx RoutingContext, legs []LegInfo) (RotationAction, error)
	Active() bool
	Source() string
	Close() error
}

// Callers go through Loader.Decide rather than holding an
// Evaluator directly so the hot-reload path is transparent.
type Loader struct {
	source  string
	path    string // "" for inline
	opts    []Option
	current atomic.Pointer[Evaluator]

	watcher   *fsnotify.Watcher
	stopWatch context.CancelFunc
	logger    func(format string, args ...any)
}

// NewLoader takes "" or "none" (no-op), "@path" (loaded and watched) or an inline script.
// Only load failures return an error.
func NewLoader(raw string, opts ...Option) (*Loader, error) {
	if raw == "" || raw == "none" {
		return &Loader{source: "<noop>", opts: opts}, nil
	}

	l := &Loader{opts: opts, logger: func(string, ...any) {}}
	for _, o := range opts {
		// Reload events are logged only if the caller passes WithLogger.
		_ = o
	}

	// preset:<name> — a curated policy embedded in the binary (no file, no
	// compile). Resolves to inline Starlark source from the presets registry.
	if name, ok := strings.CutPrefix(raw, "preset:"); ok {
		src, found := presets.Source(name)
		if !found {
			return nil, fmt.Errorf("policy: unknown preset %q (available: %s)",
				name, strings.Join(presets.Names(), ", "))
		}
		l.source = "<preset:" + name + ">"
		eval, err := NewEvaluator(l.source, src, opts...)
		if err != nil {
			return nil, fmt.Errorf("policy: preset %q failed to load: %w", name, err)
		}
		l.current.Store(eval)
		return l, nil
	}

	if after, ok := strings.CutPrefix(raw, "@"); ok {
		p, err := filepath.Abs(after)
		if err != nil {
			return nil, fmt.Errorf("policy: invalid file path: %w", err)
		}
		l.source = p
		l.path = p
		if err := l.reload(); err != nil {
			return nil, err
		}
		return l, nil
	}

	// Inline script.
	l.source = "<inline>"
	eval, err := NewEvaluator(l.source, raw, opts...)
	if err != nil {
		return nil, err
	}
	l.current.Store(eval)
	return l, nil
}

// reload reads the file and swaps in a new Evaluator, keeping the old one on error.
func (l *Loader) reload() error {
	if l.path == "" {
		return nil
	}
	data, err := os.ReadFile(l.path) //nolint:gosec
	if err != nil {
		return fmt.Errorf("policy: read %s: %w", l.path, err)
	}
	eval, err := NewEvaluator(l.source, string(data), l.opts...)
	if err != nil {
		return fmt.Errorf("policy: load %s: %w", l.path, err)
	}
	l.current.Store(eval)
	return nil
}

// Watch reloads the file on change until Close, a no-op for inline scripts. A failed reload
// keeps the old Evaluator.
func (l *Loader) Watch(logger func(format string, args ...any)) error {
	if l.path == "" {
		return nil // inline — nothing to watch
	}
	if logger != nil {
		l.logger = logger
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("policy: watcher: %w", err)
	}
	// Watch the parent directory, since editors rename files and break single-file watches.
	dir := filepath.Dir(l.path)
	if err := w.Add(dir); err != nil {
		_ = w.Close() //nolint:errcheck
		return fmt.Errorf("policy: watch %s: %w", dir, err)
	}
	l.watcher = w
	ctx, cancel := context.WithCancel(context.Background())
	l.stopWatch = cancel
	go l.watchLoop(ctx)
	return nil
}

func (l *Loader) watchLoop(ctx context.Context) {
	// Debounce, since editors save in bursts.
	var pending bool
	debounce := time.NewTimer(0)
	if !debounce.Stop() {
		<-debounce.C
	}
	const debounceWindow = 200 * time.Millisecond

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-l.watcher.Events:
			if !ok {
				return
			}
			// Filter to our specific file. Compare absolute paths
			// since events carry the path the watcher saw.
			abs, _ := filepath.Abs(ev.Name) //nolint:errcheck
			if abs != l.path {
				continue
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}
			pending = true
			if !debounce.Stop() {
				select {
				case <-debounce.C:
				default:
				}
			}
			debounce.Reset(debounceWindow)
		case <-debounce.C:
			if !pending {
				continue
			}
			pending = false
			if err := l.reload(); err != nil {
				l.logger("policy %s: reload failed, keeping previous: %v", l.path, err)
				continue
			}
			l.logger("policy %s: reloaded", l.path)
		case err, ok := <-l.watcher.Errors:
			if !ok {
				return
			}
			l.logger("policy %s: watcher error: %v", l.path, err)
		}
	}
}

// Close stops the file-watcher goroutine and releases resources.
func (l *Loader) Close() error {
	if l.stopWatch != nil {
		l.stopWatch()
	}
	if l.watcher != nil {
		return l.watcher.Close()
	}
	return nil
}

// Decide forwards to the current Evaluator. In noop mode it returns an empty RouteSpec.
func (l *Loader) Decide(ctx context.Context, rctx RoutingContext, candidates []Candidate) (RouteSpec, error) {
	eval := l.current.Load()
	if eval == nil {
		return RouteSpec{}, nil
	}
	return eval.Decide(ctx, rctx, candidates)
}

// OnLegChange forwards to the currently-loaded Evaluator's
// OnLegChange. Returns empty spec when no evaluator is loaded.
func (l *Loader) OnLegChange(ctx context.Context, rctx RoutingContext, legs []LegInfo, change LegChange) (RouteSpec, error) {
	eval := l.current.Load()
	if eval == nil {
		return RouteSpec{}, nil
	}
	return eval.OnLegChange(ctx, rctx, legs, change)
}

// OnTick forwards to the Evaluator, or returns a zero action when none is loaded.
func (l *Loader) OnTick(ctx context.Context, rctx RoutingContext, legs []LegInfo) (RotationAction, error) {
	eval := l.current.Load()
	if eval == nil {
		return RotationAction{}, nil
	}
	return eval.OnTick(ctx, rctx, legs)
}

// Source returns the human-readable source identifier (file path
// or "<inline>" or "<noop>"). Used by callers for logging.
func (l *Loader) Source() string { return l.source }

// Active reports whether an evaluator is loaded.
func (l *Loader) Active() bool { return l.current.Load() != nil }
