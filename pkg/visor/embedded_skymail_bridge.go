// Package visor pkg/visor/embedded_skymail_bridge.go c3-vis-core
// EmbeddedSkymailBridge hosts the pkg/skymailbridge SMTP server inside the visor, on the
// visor's own dmsg client. Hosts without a full visor should use cmd/smb.
package visor

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skymailbridge"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// defaultSkymailBridgeAddr is the listener used when SkymailBridgeConfig.Addr
// is empty. Matches the documented Postfix transport_map example.
const defaultSkymailBridgeAddr = "127.0.0.1:1025"

// EmbeddedSkymailBridge is the runtime state of the in-process SMTP bridge.
// Its fields mirror EmbeddedDmsgWeb to keep the lifecycle code uniform.
type EmbeddedSkymailBridge struct {
	dmsgC *dmsg.Client
	cfg   *visorconfig.SkymailBridgeConfig
	log   *logging.Logger

	mu        sync.Mutex
	running   bool
	cancel    context.CancelFunc
	done      chan struct{}
	parentCtx context.Context // captured so Start() without args works after construction
}

// newEmbeddedSkymailBridge is the constructor used by
// initEmbeddedSkymailBridge.
func newEmbeddedSkymailBridge(parentCtx context.Context, dmsgC *dmsg.Client, cfg *visorconfig.SkymailBridgeConfig, log *logging.Logger) *EmbeddedSkymailBridge {
	return &EmbeddedSkymailBridge{
		dmsgC:     dmsgC,
		cfg:       cfg,
		log:       log,
		parentCtx: parentCtx,
	}
}

// Start spawns the SMTP server and is a no-op if already running. It fails if the dmsg
// client is missing or the listener cannot bind.
func (e *EmbeddedSkymailBridge) Start() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return nil
	}
	if e.dmsgC == nil {
		return fmt.Errorf("skymail-bridge: no dmsg client available")
	}
	addr := e.cfg.Addr
	if addr == "" {
		addr = defaultSkymailBridgeAddr
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("skymail-bridge: listen %s: %w", addr, err)
	}

	ctx, cancel := context.WithCancel(e.parentCtx)
	e.cancel = cancel
	e.done = make(chan struct{})
	e.running = true

	go func() {
		defer close(e.done)
		e.serve(ctx, lis)
		e.mu.Lock()
		e.running = false
		e.mu.Unlock()
	}()
	e.log.WithField("addr", addr).Info("Embedded skymail-bridge started")
	return nil
}

// Stop signals the server to shut down and blocks until the
// goroutine returns. Idempotent.
func (e *EmbeddedSkymailBridge) Stop() error {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return nil
	}
	cancel := e.cancel
	done := e.done
	e.mu.Unlock()

	cancel()
	<-done
	e.log.Info("Embedded skymail-bridge stopped")
	return nil
}

// Running reports whether the SMTP server goroutine is alive.
func (e *EmbeddedSkymailBridge) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// Addr returns the configured listener address (or the default when empty).
func (e *EmbeddedSkymailBridge) Addr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.Addr != "" {
		return e.cfg.Addr
	}
	return defaultSkymailBridgeAddr
}

// Mode returns the configured envelope rewrite mode.
func (e *EmbeddedSkymailBridge) Mode() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.Mode != "" {
		return e.cfg.Mode
	}
	return "b"
}

func (e *EmbeddedSkymailBridge) serve(ctx context.Context, lis net.Listener) {
	cfg := skymailbridge.Config{
		Suffix:     e.cfg.Suffix,
		Mode:       e.cfg.Mode,
		HeloName:   e.cfg.HeloName,
		RemotePort: e.cfg.RemotePort,
	}
	// Each suffix travels the network it names: .dmsg over dmsg, the
	// skywire suffix (".skynet" unless configured otherwise) over a route.
	skynetSuffix := cfg.Suffix
	if skynetSuffix == "" {
		skynetSuffix = skymailbridge.DefaultSuffix
	}
	if !strings.HasPrefix(skynetSuffix, ".") {
		skynetSuffix = "." + skynetSuffix
	}
	cfg.Dialers = map[string]skymailbridge.Dialer{
		".dmsg": &visorDmsgDialer{c: e.dmsgC},
	}
	if skynetSuffix != ".dmsg" {
		cfg.Dialers[skynetSuffix] = skynetMailDialer{}
	}
	if err := skymailbridge.Serve(ctx, lis, nil, cfg, e.log); err != nil && err != context.Canceled {
		e.log.WithError(err).Warn("skymail-bridge runtime stopped")
	}
}

// skynetMailDialer reaches a .skynet address over a skywire route only. A failed route is
// reported and never replaced with dmsg, since the suffix picks the network.
type skynetMailDialer struct{}

func (skynetMailDialer) Dial(ctx context.Context, peer cipher.PubKey, port uint16) (net.Conn, error) {
	return appnet.DialContext(ctx, appnet.Addr{Net: appnet.TypeSkynet, PubKey: peer, Port: routing.Port(port)})
}

type visorDmsgDialer struct{ c *dmsg.Client }

func (d *visorDmsgDialer) Dial(ctx context.Context, peer cipher.PubKey, port uint16) (net.Conn, error) {
	return d.c.Dial(ctx, dmsg.Addr{PK: peer, Port: port})
}

// initEmbeddedSkymailBridge always constructs the runtime and starts it only if Enable is
// true, so the UI can turn it on without a visor restart.
func initEmbeddedSkymailBridge(ctx context.Context, v *Visor, log *logging.Logger) error {
	if v.conf == nil || v.conf.SkymailBridge == nil {
		log.Debug("skymail_bridge section absent; not constructing bridge")
		return nil
	}
	if v.dmsgC == nil {
		log.Warn("skymail_bridge configured but dmsg client not available; skipping")
		return nil
	}

	// Wait for the visor's dmsg client to be ready before constructing
	// so any auto-start path has a usable session at hand.
	select {
	case <-v.dmsgC.Ready():
	case <-ctx.Done():
		return ctx.Err()
	}

	runtime := newEmbeddedSkymailBridge(ctx, v.dmsgC, v.conf.SkymailBridge, log)
	v.initLock.Lock()
	v.embeddedSkymailBridge = runtime
	v.initLock.Unlock()

	if v.conf.SkymailBridge.Enable {
		if err := runtime.Start(); err != nil {
			log.WithError(err).Warn("failed to auto-start skymail-bridge")
		}
	} else {
		log.Info("Embedded skymail-bridge constructed but not started (enable=false); toggle via RPC")
	}
	return nil
}
