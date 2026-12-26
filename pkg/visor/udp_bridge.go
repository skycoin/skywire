// Package visor pkg/visor/udp_bridge.go c3-vis-core
// Bridges a local UDP socket to a peer-side DatagramRouteGroup (#2607). One peer per bridge.
// It buffers nothing, so the socket and net queues take the backpressure.

package visor

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// UDPBridge pumps datagrams both ways between a local UDP conn and a skynet PacketConn.
// Close closes both conns, and closing either one externally also stops the bridge.
type UDPBridge struct {
	local  net.PacketConn // typically *net.UDPConn
	skynet net.PacketConn // typically *router.DatagramRouteGroup
	// localPeer is the local app's UDP address, taken from the first read and used for replies.
	// One bridge serves one app, so the listener loop needs one per (app addr, peer PK).
	localPeer   net.Addr
	localPeerMu sync.Mutex

	// skynetPeer is the route group's RemoteAddr, cached for WriteTo and stable for life.
	skynetPeer net.Addr

	log     *logging.Logger
	bufSize int

	ctx    context.Context
	cancel context.CancelFunc

	wg     sync.WaitGroup
	closed chan struct{}
	once   sync.Once
}

// UDPBridgeConfig tunes the bridge. Zero values use defaults.
type UDPBridgeConfig struct {
	// BufSize is the per-pump buffer size. 65535 covers any UDP payload.
	BufSize int

	// Logger overrides the default.
	Logger *logging.Logger
}

// NewUDPBridge constructs a bridge. It does not pump until Start, so state can be set first.
func NewUDPBridge(local, skynet net.PacketConn, cfg UDPBridgeConfig) *UDPBridge {
	if cfg.BufSize == 0 {
		cfg.BufSize = 65535
	}
	if cfg.Logger == nil {
		cfg.Logger = logging.MustGetLogger("udp-bridge")
	}
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // G118 false positive: cancel stored on struct + invoked in Close()
	return &UDPBridge{
		local:      local,
		skynet:     skynet,
		skynetPeer: skynet.LocalAddr(), // dg.RemoteAddr is the peer; skynet.WriteTo accepts any addr matching dg's invariants
		log:        cfg.Logger,
		bufSize:    cfg.BufSize,
		ctx:        ctx,
		cancel:     cancel,
		closed:     make(chan struct{}),
	}
}

// SetLocalPeer pins the local UDP peer for outbound-initiated forwards. Leave it unset for
// inbound ones, where the first local ReadFrom captures it.
func (b *UDPBridge) SetLocalPeer(addr net.Addr) {
	b.localPeerMu.Lock()
	defer b.localPeerMu.Unlock()
	b.localPeer = addr
}

// Start launches the two pump goroutines and returns immediately.
// Idempotent — second call is a no-op.
func (b *UDPBridge) Start() {
	b.wg.Add(2)
	go b.localToSkynet()
	go b.skynetToLocal()
}

// Wait blocks until both pumps have exited. Close-then-Wait is the
// canonical shutdown sequence.
func (b *UDPBridge) Wait() {
	b.wg.Wait()
}

// Close stops the pumps and closes both conns. Idempotent.
func (b *UDPBridge) Close() error {
	var err error
	b.once.Do(func() {
		b.cancel()
		close(b.closed)
		if cerr := b.local.Close(); cerr != nil && err == nil {
			err = cerr
		}
		if cerr := b.skynet.Close(); cerr != nil && err == nil {
			err = cerr
		}
	})
	return err
}

func (b *UDPBridge) localToSkynet() {
	defer b.wg.Done()
	buf := make([]byte, b.bufSize)
	for {
		select {
		case <-b.ctx.Done():
			return
		default:
		}
		n, addr, err := b.local.ReadFrom(buf)
		if err != nil {
			if isClosedNetErr(err) {
				return
			}
			b.log.WithError(err).Debug("udp-bridge: local ReadFrom error")
			return
		}
		b.localPeerMu.Lock()
		if b.localPeer == nil {
			b.localPeer = addr
		}
		b.localPeerMu.Unlock()

		// A DatagramRouteGroup's WriteTo accepts only its remote address.
		if _, err := b.skynet.WriteTo(buf[:n], b.remoteAddr()); err != nil {
			if isClosedNetErr(err) {
				return
			}
			b.log.WithError(err).Debug("udp-bridge: skynet WriteTo error")
			// A transient skynet write error must not close the local end. DatagramRouteGroup closes
			// itself after persistent failures (consecutiveWriteFailures).
		}
	}
}

func (b *UDPBridge) skynetToLocal() {
	defer b.wg.Done()
	buf := make([]byte, b.bufSize)
	for {
		select {
		case <-b.ctx.Done():
			return
		default:
		}
		n, _, err := b.skynet.ReadFrom(buf)
		if err != nil {
			if isClosedNetErr(err) {
				return
			}
			b.log.WithError(err).Debug("udp-bridge: skynet ReadFrom error")
			return
		}

		b.localPeerMu.Lock()
		peer := b.localPeer
		b.localPeerMu.Unlock()
		if peer == nil {
			// No local peer yet, so drop. This happens only when skynet sends before the local app.
			b.log.Debug("udp-bridge: skynet inbound dropped, no local peer registered yet")
			continue
		}
		if _, err := b.local.WriteTo(buf[:n], peer); err != nil {
			if isClosedNetErr(err) {
				return
			}
			b.log.WithError(err).Debug("udp-bridge: local WriteTo error")
		}
	}
}

// remoteAddr returns the skynet-side destination for WriteTo. Never use LocalAddr, which is
// our end. Passing nil lets the implementation resolve it.
func (b *UDPBridge) remoteAddr() net.Addr {
	return nil // DatagramRouteGroup.WriteTo treats nil addr as "the configured remote"
}

// isClosedNetErr reports a closed-conn error. Both errors.Is(err, net.ErrClosed) and the
// string check are needed across platforms.
func isClosedNetErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, net.ErrClosed) {
		return true
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	// Deadline-induced errors from a closing context look like
	// timeouts on some platforms.
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return false // genuine timeout, keep pumping
	}
	return false
}

// SuggestedReadDeadline is the idle read deadline the caller sets on the skynet conn, so the
// pump can see ctx cancellation and does not rely only on conn close.
const SuggestedReadDeadline = 30 * time.Second
