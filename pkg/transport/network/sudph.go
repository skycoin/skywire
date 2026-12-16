// Package network pkg/transport/network/sudph.go c2-net-transport
package network

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	kcp "github.com/0magnet/kcp-go/v5"
	"github.com/AudriusButkevicius/pfilter"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/transport/network/handshake"
	"github.com/skycoin/skywire/pkg/transport/network/packetfilter"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	// holePunchMessage is sent in a dummy UDP packet that is sent by both parties to establish UDP hole punching.
	holePunchMessage = "holepunch"
	// dialConnPriority and visorsConnPriority are used to set an order how connection filters apply.
	dialConnPriority   = 2
	visorsConnPriority = 3
	dialTimeout        = 30 * time.Second
)

type sudphClient struct {
	*resolvedClient
	filter          *pfilter.PacketFilter
	packetListener  net.PacketConn
	sudphVisorsConn net.PacketConn
	port            int
	// sharedConn, when set, is the UDP socket sudph listens over instead of
	// binding its own — the sudph virtual conn of a unified transport_port socket
	// (see udpDemux). nil = bind a dedicated socket (default / per-type-port).
	// sudph's internal pfilter still wraps it exactly as it wraps a real socket.
	sharedConn net.PacketConn
	// bound is closed once the address resolver has taken the binding.
	bound     chan struct{}
	boundOnce sync.Once
}

// makeSudphClient is the build-tagged SUDPH constructor used by MakeClient. The
// TinyGo build (sudph_tinygo.go) returns an unsupported error so the browser
// graph never pulls kcp-go/pfilter (which transitively import quic-go).
func makeSudphClient(resolved *resolvedClient, port int) (Client, error) { //nolint:unparam // error is for build-tag parity with the tinygo stub
	return newSudph(resolved, port), nil
}

func newSudph(resolved *resolvedClient, port int) Client {
	client := &sudphClient{resolvedClient: resolved, port: port, bound: make(chan struct{})}
	client.netType = types.SUDPH
	return client
}

// Start implements Client interface
func (c *sudphClient) Start() error {
	if c.connListener != nil {
		return ErrAlreadyListening
	}
	go c.serve()
	return nil
}

func (c *sudphClient) serve() {
	lis, err := c.listen()
	if err != nil {
		c.log.Errorf("Failed to listen on port: %v", err)
		return
	}
	c.acceptTransports(lis)
}

// listen
func (c *sudphClient) listen() (net.Listener, error) {
	var packetListener net.PacketConn
	if c.sharedConn != nil {
		// Unified transport port: filter over the shared socket's sudph demux conn
		// instead of binding our own. The master socket lifecycle stays with the
		// demux; pfilter wraps the virtual conn exactly as it would a real socket.
		packetListener = c.sharedConn
	} else {
		var err error
		packetListener, err = listenWithFallback(c.genericClient, &c.port, func(addr string) (net.PacketConn, error) {
			return c.socks().ListenPacket("udp", addr)
		})
		if err != nil {
			return nil, err
		}
	}
	c.packetListener = packetListener
	c.filter = pfilter.NewPacketFilter(packetListener)
	c.sudphVisorsConn = c.filter.NewConn(visorsConnPriority, nil)
	c.filter.Start()
	c.log.Debug("Binding")
	// BindSUDPH lives on the SUDPHBinder extension (not the base APIClient) so
	// the pfilter-typed method stays out of the browser build; every real AR
	// client implements it on native.
	addrCh, err := c.ar.(addrresolver.SUDPHBinder).BindSUDPH(c.filter, c.makeBindHandshake())
	if err != nil {
		// BindSUDPH may fail when the AR has no UDP target (dmsg-only AR
		// without a published udp_address). Release the listener so we
		// don't leak the UDP port — keeping it open after a failed bind
		// served no purpose and made later restarts noisier on shared
		// hosts.
		if closeErr := packetListener.Close(); closeErr != nil {
			c.log.WithError(closeErr).Warn("Failed to close UDP listener after BindSUDPH error")
		}
		c.packetListener = nil
		c.filter = nil
		c.sudphVisorsConn = nil
		return nil, err
	}

	_, localPort, err := net.SplitHostPort(packetListener.LocalAddr().String())
	if err != nil {
		return nil, err
	}

	c.log.Debugf("Successfully bound sudph to port %s", localPort)
	c.boundOnce.Do(func() { close(c.bound) })

	go c.acceptAddresses(c.sudphVisorsConn, addrCh)
	return kcp.ServeConn(nil, 0, 0, pushPacketConn(c.sudphVisorsConn))
}

// make a handshake function that is compatible with address resolver interface
func (c *sudphClient) makeBindHandshake() func(in net.Conn) (net.Conn, error) {
	emptyAddr := dmsg.Addr{PK: cipher.PubKey{}, Port: 0}
	hs := handshake.InitiatorHandshake(c.SK(), dmsg.Addr{PK: c.PK(), Port: 0}, emptyAddr)
	return func(in net.Conn) (net.Conn, error) {
		return doHandshake(in, hs, types.SUDPH, handshake.Timeout, c.log)
	}
}

// acceptAddresses will read visor addresses from addrCh and send holepunch
// packets to them
// Basically each address coming from addrCh is a dial request from some remote
// visor to us. Dialing visor contacts address resolver and gives the address to
// it, address resolver in turn sends us this address.
func (c *sudphClient) acceptAddresses(conn net.PacketConn, addrCh <-chan addrresolver.RemoteVisor) {
	// Cache resolved LAN addresses to avoid repeated Resolve calls which may
	// trigger additional notifications from the address resolver
	type lanCache struct {
		addresses []string
		port      string
	}
	sameLANCache := make(map[cipher.PubKey]*lanCache)

	for addr := range addrCh {
		// Check if the remote visor shares our public IP (same LAN)
		// If so, try to send hole punch to their LAN addresses instead
		localPublicIP := c.ar.LocalPublicIP()
		remoteIP := addr.Addr
		if host, _, err := net.SplitHostPort(remoteIP); err == nil {
			remoteIP = host
		}

		if localPublicIP != "" && remoteIP == localPublicIP {
			// Same public IP - check cache first, then resolve if needed
			cached, ok := sameLANCache[addr.PK]
			if !ok {
				c.log.Debugf("Remote visor %s shares same public IP, resolving LAN addresses", addr.PK.String())
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				visorData, err := c.ar.Resolve(ctx, string(c.netType), addr.PK)
				cancel()
				if err == nil && len(visorData.Addresses) > 0 {
					// Filter to usable LAN addresses
					var lanAddrs []string
					for _, lanHost := range visorData.Addresses {
						if lanHost == "127.0.0.1" || lanHost == "::1" || lanHost == localPublicIP {
							continue
						}
						lanAddrs = append(lanAddrs, lanHost)
					}
					cached = &lanCache{addresses: lanAddrs, port: visorData.Port}
				} else {
					cached = &lanCache{} // Empty cache to avoid retrying
					c.log.WithError(err).Debug("Failed to resolve LAN addresses, falling back to public IP")
				}
				sameLANCache[addr.PK] = cached
			}

			if len(cached.addresses) > 0 {
				// Send hole punch to cached LAN addresses
				for _, lanHost := range cached.addresses {
					lanAddr := net.JoinHostPort(lanHost, cached.port)
					udpAddr, err := net.ResolveUDPAddr("udp", lanAddr)
					if err != nil {
						continue
					}
					c.announceDial(types.SUDPH, udpAddr.String())
					conn.WriteTo([]byte(holePunchMessage), udpAddr) //nolint:errcheck,gosec
				}
				continue // Skip the public IP hole punch
			}
		}

		udpAddr, err := net.ResolveUDPAddr("udp", addr.Addr)
		if err != nil {
			c.log.WithError(err).Errorf("Failed to resolve UDP address %q", addr)
			continue
		}
		c.announceDial(types.SUDPH, udpAddr.String())

		conn.WriteTo([]byte(holePunchMessage), udpAddr) //nolint:errcheck,gosec
	}
}

// Dial implements interface
//
// SUDPH dialing requires a working PacketFilter, which listen() sets up
// in the goroutine spawned by Start(). If listen() failed (most
// commonly because BindSUDPH found no UDP target on the address
// resolver — a DMSG-only AR with no published udp_address), it nils
// out c.filter and returns. The client stays attached to the network
// manager and remains dialable. Without the guard below the next dial
// panics on c.filter.NewConn (nil deref) and crashes the visor
// process. Production stack:
//
//	pfilter.(*PacketFilter).NewConn(0x0, …)  sudph.go:dial
//	(*sudphClient).dial → dialWithTimeout → resolvedClient.dialVisor
//	→ ManagedTransport.Dial → saveTransportInternal goroutine
//
// Returning a clean error here lets the transport manager log
// "SUDPH unavailable" and move on instead of taking the whole visor
// down.
func (c *sudphClient) Dial(ctx context.Context, rPK cipher.PubKey, rPort uint16) (Transport, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}
	if c.filter == nil || c.packetListener == nil {
		return nil, fmt.Errorf("SUDPH not available (listen failed; check address resolver UDP binding)")
	}
	// this will lookup visor address in address resolver and then dial that address
	conn, err := c.dialVisor(ctx, rPK, c.dialWithTimeout)
	if err != nil {
		return nil, err
	}

	tp, err := c.initTransport(ctx, conn, rPK, rPort)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return tp, nil
}

func (c *sudphClient) dialWithTimeout(ctx context.Context, addr string) (net.Conn, error) {
	timedCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	c.log.Debugf("Dialing %v", addr)

	for {
		select {
		case <-timedCtx.Done():
			return nil, timedCtx.Err()
		default:
			conn, err := c.dial(addr)
			if err == nil {
				c.log.Debugf("Dialed %v", addr)
				return conn, nil
			}
			c.log.WithError(err).
				Debugf("Failed to dial %v, trying again", addr)
			// Brief pause before retry to avoid tight loop
			select {
			case <-timedCtx.Done():
				return nil, timedCtx.Err()
			case <-time.After(1 * time.Second):
			}
		}
	}
}

// dial will send holepunch packet to the remote addr over UDP, and
// return the connection
func (c *sudphClient) dial(remoteAddr string) (net.Conn, error) {
	if c.filter == nil {
		// Listen() failed earlier and cleared c.filter. Dial() should
		// have caught this, but a Close() on a parallel path could
		// race. Bail safely instead of nil-deref'ing.
		return nil, fmt.Errorf("SUDPH packet filter not initialized")
	}

	rAddr, err := net.ResolveUDPAddr("udp", remoteAddr)
	if err != nil {
		return nil, fmt.Errorf("net.ResolveUDPAddr (remote): %w", err)
	}
	c.announceDial(types.SUDPH, rAddr.String())

	dialConn := c.filter.NewConn(dialConnPriority, packetfilter.NewKCPConversationFilter(c.mLog))

	if _, err := dialConn.WriteTo([]byte(holePunchMessage), rAddr); err != nil {
		dialConn.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("dialConn.WriteTo: %w", err)
	}

	kcpConn, err := kcp.NewConn(remoteAddr, nil, 0, 0, pushPacketConn(dialConn))
	if err != nil {
		dialConn.Close() //nolint:errcheck,gosec
		return nil, err
	}

	return kcpConn, nil
}

// Close implements Client interface
// Overrides genericClient.Close to also close the underlying packet connection
func (c *sudphClient) Close() error {
	// First call parent Close to stop acceptTransports loop and close KCP listener
	err := c.resolvedClient.Close()

	// Close the underlying UDP packet connection to stop PacketFilter loop
	// This must be done before closing sudphVisorsConn to prevent the filter
	// from trying to write to a closed connection
	if c.packetListener != nil {
		if closeErr := c.packetListener.Close(); closeErr != nil {
			c.log.WithError(closeErr).Warn("Failed to close packet listener")
		}
	}

	// Close sudphVisorsConn to unblock acceptAddresses goroutine
	if c.sudphVisorsConn != nil {
		if closeErr := c.sudphVisorsConn.Close(); closeErr != nil {
			c.log.WithError(closeErr).Warn("Failed to close SUDPH visors connection")
		}
	}

	return err
}

// plainPacketConn hides everything but net.PacketConn. kcp-go v5.6 batches IO
// on any conn with ReadMsgUDP and then needs a net.Conn, which pfilter's is not.
func plainPacketConn(c net.PacketConn) net.PacketConn { return struct{ net.PacketConn }{c} }

// pushPacketConn is plainPacketConn that keeps pfilter's packet receiver, so a
// KCP session or listener reads on the filter's goroutine instead of its own.
func pushPacketConn(c net.PacketConn) net.PacketConn {
	if p, ok := c.(kcp.PacketPusher); ok {
		return struct {
			net.PacketConn
			kcp.PacketPusher
		}{c, p}
	}
	return plainPacketConn(c)
}

var _ PushSource = (*kcp.UDPSession)(nil)

// WaitBound blocks until the address resolver has taken this client's
// binding, which a dial needs, or until ctx ends.
func (c *sudphClient) WaitBound(ctx context.Context) error {
	if c.bound == nil {
		return nil
	}
	select {
	case <-c.bound:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("sudph: no address resolver binding yet: %w", ctx.Err())
	}
}
