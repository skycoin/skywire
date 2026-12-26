// Package visor pkg/visor/embedded_wisp.go c3-vis-core
// In-process Wisp server on a vnet port, since a browser tab cannot serve WebSockets.
// Egress is the visor's skysocks-client, which must be dialed through vnet.
package visor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sync"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/0magnet/wisp"
	"golang.org/x/net/proxy"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/vpnrouter/meshgw"
)

// vnetForward reaches a virtual-loopback address as a proxy.Dialer.
// On a native visor vnet.DialTimeout is net.DialTimeout.
type vnetForward struct{}

// Dial implements proxy.Dialer.
func (vnetForward) Dial(network, addr string) (net.Conn, error) {
	return vnet.DialTimeout(network, addr, 10*time.Second)
}

// EmbeddedWisp holds the runtime state of the in-process Wisp server. Safe for
// concurrent Start/Stop.
type EmbeddedWisp struct {
	cfg *visorconfig.WispConfig
	log *logging.Logger
	// bindPort replaces DefaultWispPort; tests use it to bind a free port.
	bindPort uint
	// mesh, when set, carries .dmsg and .skynet names over the mesh.
	mesh *meshgw.Gateway

	mu     sync.Mutex
	lis    net.Listener
	cancel context.CancelFunc
}

// newEmbeddedWisp builds the runtime without starting it. A nil cfg is the
// defaults.
func newEmbeddedWisp(cfg *visorconfig.WispConfig, log *logging.Logger) *EmbeddedWisp {
	if cfg == nil {
		cfg = &visorconfig.WispConfig{}
	}
	return &EmbeddedWisp{cfg: cfg, log: log}
}

// port is the virtual-loopback port to bind.
func (w *EmbeddedWisp) port() uint {
	if w.bindPort != 0 {
		return w.bindPort
	}
	return visorconfig.DefaultWispPort
}

// upstream is the SOCKS5 proxy the streams leave through.
func (w *EmbeddedWisp) upstream() string {
	if w.cfg.UpstreamSOCKS != "" {
		return w.cfg.UpstreamSOCKS
	}
	// The proxy app's SOCKS5 listener, not its dmsg port.
	return skyenv.SkysocksClientAddr
}

// Addr reports the address the server is bound to, or "" when it is stopped.
func (w *EmbeddedWisp) Addr() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lis == nil {
		return ""
	}
	return w.lis.Addr().String()
}

// Running reports whether the server is bound.
func (w *EmbeddedWisp) Running() bool { return w.Addr() != "" }

// Start binds the virtual-loopback port and serves sessions until Stop.
func (w *EmbeddedWisp) Start() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lis != nil {
		return errors.New("wisp: already started")
	}

	egress, err := wisp.NewSocksEgressThrough(w.upstream(), vnetForward{})
	if err != nil {
		return fmt.Errorf("wisp egress: %w", err)
	}
	var eg wisp.Egress = egress
	if w.mesh != nil {
		eg = &meshEgress{next: egress, gw: w.mesh}
	}
	srv, err := wisp.NewServer(wisp.Config{
		Egress: eg,
		Buffer: w.cfg.Buffer,
		Log:    w.log.Slog(),
	})
	if err != nil {
		return fmt.Errorf("wisp server: %w", err)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", w.port())
	lis, err := vnet.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("wisp listen %s: %w", addr, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.lis, w.cancel = lis, cancel

	go w.serve(ctx, srv, lis)
	w.log.Infof("Embedded wisp server on %s, egress %s", addr, eg.Describe())
	return nil
}

// serve accepts conns and runs one session on each.
func (w *EmbeddedWisp) serve(ctx context.Context, srv *wisp.Server, lis net.Listener) {
	for {
		conn, err := lis.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
			default:
				w.log.WithError(err).Debug("wisp accept ended")
			}
			return
		}
		// One session per conn. A page reload drops the conn and its streams.
		go srv.ServeConn(ctx, conn)
	}
}

// Stop releases the port. It is safe to call when already stopped.
func (w *EmbeddedWisp) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lis == nil {
		return nil
	}
	w.cancel()
	err := w.lis.Close()
	w.lis, w.cancel = nil, nil
	w.log.Info("Embedded wisp server stopped")
	return err
}

// initEmbeddedWisp starts the server only on a browser-tab visor, since only page JS can
// reach it. The wisp config section only tunes the server.
func initEmbeddedWisp(_ context.Context, v *Visor, log *logging.Logger) error {
	if runtime.GOOS != "js" {
		return nil
	}
	var cfg *visorconfig.WispConfig
	if v.conf != nil {
		cfg = v.conf.Wisp
	}
	w := newEmbeddedWisp(cfg, log)
	if gw, err := meshgw.New(v.wispMeshDial, wispMeshCIDR, v.browseAliases(), log.FieldLogger); err == nil {
		gw.SetNames(v.contactNameLookup)
		w.mesh = gw
	} else {
		log.WithError(err).Warn("wisp: no mesh names")
	}
	v.initLock.Lock()
	v.embeddedWisp = w
	v.initLock.Unlock()

	if err := w.Start(); err != nil {
		// Not fatal: a port already claimed by another wasm instance in
		// the same page is a normal collision, not a broken visor.
		log.WithError(err).Warn("failed to start the embedded wisp server")
	}
	return nil
}

// compile-time proof the forward dialer satisfies what the egress wants.
var _ proxy.Dialer = vnetForward{}
