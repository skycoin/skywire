// Package appnet pkg/app/appnet/skywire_networker.go c2-vis-appsvc
package appnet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

var (
	// ErrPortAlreadyBound is being returned when the desired port is already bound to.
	ErrPortAlreadyBound = errors.New("port already bound")
	// ErrClosedConn is returned when listening on a closed connection. It wraps
	// net.ErrClosed so accept loops treat it as terminal.
	ErrClosedConn = fmt.Errorf("listening on closed connection: %w", net.ErrClosed)
)

// SkywireNetworker implements `Networker` for skynet.
type SkywireNetworker struct {
	log       logging.FieldLogger
	r         router.Router
	porter    *netutil.Porter
	isServing atomic.Int32

	// appDirectMux carries direct-transport app dials (route ID 0), tried before route
	// setup. It is set once by SetAppDirectMux at visor init.
	appDirectMux *transport.VStreamMux
	// appDirectAccepting stops repeated SetAppDirectMux calls from starting duplicate accept
	// goroutines.
	appDirectAccepting atomic.Int32
}

// directDialHandshakeTimeout bounds the wait for the peer to ack a direct dial's port
// handshake.
const directDialHandshakeTimeout = 5 * time.Second

// NewSkywireNetworker constructs skywire networker.
func NewSkywireNetworker(l logging.FieldLogger, r router.Router) Networker {
	return &SkywireNetworker{
		log:    l,
		r:      r,
		porter: netutil.NewPorter(netutil.PorterMinEphemeral),
	}
}

// Router returns the router this networker dials through, for app-server ingress paths
// that need it for more than a dial.
func (r *SkywireNetworker) Router() router.Router { return r.r }

// Dial dials remote `addr` via `skynet`.
func (r *SkywireNetworker) Dial(addr Addr) (net.Conn, error) {
	return r.DialContext(context.Background(), addr)
}

// DialContext dials remote `addr` via `skynet` with context.
func (r *SkywireNetworker) DialContext(ctx context.Context, addr Addr) (conn net.Conn, err error) {
	return r.DialContextWithOptions(ctx, addr, nil)
}

// DialContextWithOptions dials addr via skynet. It tries a direct vstream on an existing
// transport first and falls back to route setup.
func (r *SkywireNetworker) DialContextWithOptions(ctx context.Context, addr Addr, opts *router.DialOptions) (conn net.Conn, err error) {
	localPort, freePort, err := r.porter.ReserveEphemeral(ctx, nil)
	if err != nil {
		return nil, err
	}

	// ensure ports are freed on error.
	defer func() {
		if err != nil {
			freePort()
		}
	}()

	if opts == nil {
		opts = router.DefaultDialOptions()
	}
	// Put the app name from the context on opts, so router-side logs are tagged with it.
	if opts.AppName == "" {
		opts.AppName = AppNameFromContext(ctx)
	}

	if opts.LocalOnly {
		directConn, err := r.dialLocal(ctx, addr, opts)
		if err != nil {
			return nil, err
		}
		return &SkywireConn{Conn: directConn, freePort: freePort}, nil
	}

	// Take the direct shortcut only with min-hops <= 1 and no per-dial mux. min_hops is read
	// through the router, as opts.MinHops 0 means inherit. Carrier dials are exempt.
	if r.directShortcutEligible(opts, CarrierDial(ctx)) {
		if directConn, ok := r.tryDirectDial(addr, opts.AppName); ok {
			return &SkywireConn{
				Conn:     directConn,
				freePort: freePort,
			}, nil
		}
	}

	conn, err = r.r.DialRoutes(ctx, addr.PubKey, routing.Port(localPort), addr.Port, opts)
	if err != nil {
		return nil, err
	}

	return &SkywireConn{
		Conn:     conn,
		nrg:      conn.(*router.NoiseRouteGroup),
		freePort: freePort,
	}, nil
}

// ErrNoLocalLink is a local-only dial's answer when the peer has no direct
// link and is not on this visor's local network.
var ErrNoLocalLink = errors.New("no direct link to a peer on the local network")

// dialLocal dials directly to a peer on the local network, making the transport if there
// is none. It honors min-hops like the shortcut.
func (r *SkywireNetworker) dialLocal(ctx context.Context, addr Addr, opts *router.DialOptions) (net.Conn, error) {
	if r.appDirectMux == nil || !r.directShortcutEligible(opts, CarrierDial(ctx)) {
		return nil, ErrNoLocalLink
	}
	if err := r.appDirectMux.EnsureLocalTransport(ctx, addr.PubKey); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoLocalLink, err)
	}
	conn, ok := r.tryDirectDial(addr, opts.AppName)
	if !ok {
		return nil, ErrNoLocalLink
	}
	return conn, nil
}

// directShortcutEligible reports whether a dial may skip route setup: carrier dials, or
// min-hops <= 1 with opts.MuxRoutes unset (0).
func (r *SkywireNetworker) directShortcutEligible(opts *router.DialOptions, carrier bool) bool {
	// An adoption re-points an existing route group; there is no shortcut to it.
	if opts.MuxRoutes != 0 || opts.AdoptReservePort != 0 {
		return false
	}
	// EffectiveMinHops takes the max of the global and per-dial values, so this exemption
	// cannot be a lower per-dial value.
	if carrier {
		return true
	}
	return r.r.EffectiveMinHops(opts) <= 1
}

// DialPacketContext opens a datagram conn (#2607) over route setup. The remote port must
// have called RegisterDatagramPort, as there is no wire negotiation.
func (r *SkywireNetworker) DialPacketContext(ctx context.Context, addr Addr) (_ DatagramPacketConn, err error) {
	localPort, freePort, err := r.porter.ReserveEphemeral(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			freePort()
		}
	}()

	opts := router.DefaultDialOptions()
	opts.AppName = AppNameFromContext(ctx)
	// Datagrams need route setup and do not support the direct path or mux fan-out yet, so
	// MuxRoutes stays unset.

	reliable, dg, err := r.r.DialRoutesDatagram(ctx, addr.PubKey, routing.Port(localPort), addr.Port, opts)
	if err != nil {
		return nil, err
	}

	return &skywirePacketConn{
		DatagramRouteGroup: dg,
		reliable:           reliable,
		freePort:           freePort,
	}, nil
}

// skywirePacketConn is the DatagramRouteGroup handed to apps. It also owns the reliable
// route it rides on and the reserved local port.
type skywirePacketConn struct {
	*router.DatagramRouteGroup
	reliable  net.Conn
	freePort  func()
	closeOnce sync.Once
}

// Close tears down the sibling, then the reliable route (which reaps the peer's sibling),
// then the local port. Idempotent.
func (c *skywirePacketConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		dErr := c.DatagramRouteGroup.Close()
		rErr := c.reliable.Close()
		c.freePort()
		if rErr != nil {
			err = rErr
			return
		}
		err = dErr
	})
	return err
}

// compile-time check that the wrapper still satisfies the app-facing
// datagram contract after overriding Close.
var _ DatagramPacketConn = (*skywirePacketConn)(nil)

// tryDirectDial dials addr over the AppDirectMux and returns false on any failure, so
// the caller falls back to route setup. Errors are only debug logged.
func (r *SkywireNetworker) tryDirectDial(addr Addr, appName string) (net.Conn, bool) {
	mux := r.appDirectMux
	if mux == nil {
		return nil, false
	}
	stream, err := mux.Dial(addr.PubKey, appName)
	if err != nil {
		r.log.WithField("remote", addr.PubKey.String()).
			WithError(err).
			Debug("Direct app dial: vstream dial failed, falling through to route setup")
		return nil, false
	}
	return r.finishDirectDial(stream, addr)
}

// finishDirectDial sends the 2-byte BE port and reads an ack (0x00 listener, 0x01 none).
// Older remotes send no ack, so the caller falls back.
func (r *SkywireNetworker) finishDirectDial(stream *transport.VStream, addr Addr) (net.Conn, bool) {
	hdr := make([]byte, 2)
	binary.BigEndian.PutUint16(hdr, uint16(addr.Port))
	if _, err := stream.Write(hdr); err != nil {
		r.log.WithField("remote", addr.PubKey.String()).
			WithError(err).
			Debug("Direct dial: port-header write failed, falling through to route setup")
		stream.Close() //nolint:errcheck,gosec
		return nil, false
	}
	ack := make([]byte, 1)
	ackErr := readWithTimeout(stream, ack, directDialHandshakeTimeout)
	if ackErr != nil {
		r.log.WithField("remote", addr.PubKey.String()).
			WithError(ackErr).
			Debug("Direct dial: ack not received, falling through to route setup")
		stream.Close() //nolint:errcheck,gosec
		return nil, false
	}
	if ack[0] != 0x00 {
		r.log.WithField("remote", addr.PubKey.String()).
			WithField("port", addr.Port).
			Debug("Direct dial: remote rejected (no listener), falling through to route setup")
		stream.Close() //nolint:errcheck,gosec
		return nil, false
	}
	r.log.WithField("remote", addr.PubKey.String()).
		WithField("port", addr.Port).
		Debug("Direct dial succeeded (no setup-node)")
	return &directConn{VStream: stream, remote: addr.PubKey}, true
}

// readWithTimeout reads len(buf) bytes within d, as VStream has no read deadline. The
// caller must close the stream on timeout so the read goroutine exits.
func readWithTimeout(rdr io.Reader, buf []byte, d time.Duration) error {
	ch := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(rdr, buf)
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-time.After(d):
		return errors.New("read timed out")
	}
}

// directConn wraps a transport vstream as a net.Conn. Its addresses are minimal stubs,
// as apps only inspect them on route-based conns.
type directConn struct {
	*transport.VStream
	remote cipher.PubKey
}

func (c *directConn) LocalAddr() net.Addr     { return Addr{Net: TypeSkynet} }
func (c *directConn) RemoteAddr() net.Addr    { return Addr{Net: TypeSkynet, PubKey: c.remote} }
func (c *directConn) RemotePK() cipher.PubKey { return c.remote }

// SetAppDirectMux installs the AppDirectMux and starts the accept loop for direct dials.
// Repeated calls are no-ops.
func (r *SkywireNetworker) SetAppDirectMux(mux *transport.VStreamMux) {
	r.appDirectMux = mux
	if mux == nil {
		return
	}
	if !r.appDirectAccepting.CompareAndSwap(0, 1) {
		return
	}
	go r.serveDirectMux(mux)
}

// serveDirectMux accepts direct-dial vstreams and hands each to the listener for its
// 2-byte destination port, closing those with none.
func (r *SkywireNetworker) serveDirectMux(mux *transport.VStreamMux) {
	log := r.log.WithField("loop", "direct-app-mux")
	log.Info("Direct app-dial accept loop started")
	for {
		stream, err := mux.Accept()
		if err != nil {
			log.WithError(err).Debug("Direct app-dial accept loop stopped")
			return
		}
		go r.handleDirectStream(stream)
	}
}

// handleDirectStream reads the port header and feeds the conn to its listener, closing
// the stream on any failure.
func (r *SkywireNetworker) handleDirectStream(stream *transport.VStream) {
	log := r.log.WithField("remote", stream.RemotePK().String())
	hdr := make([]byte, 2)
	// VStream has no read deadline, so time the header read here. A stuck peer leaks at most
	// one goroutine, and the stream is closed below.
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(stream, hdr)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			log.WithError(err).Debug("Direct app-dial: failed to read port header")
			stream.Close() //nolint:errcheck,gosec
			return
		}
	case <-time.After(directDialHandshakeTimeout):
		log.Debug("Direct app-dial: port-header read timed out")
		stream.Close() //nolint:errcheck,gosec
		return
	}
	port := binary.BigEndian.Uint16(hdr)
	lisIfc, ok := r.porter.PortValue(port)
	if !ok {
		log.WithField("port", port).Debug("Direct app-dial: no listener for port")
		// Send a 0x01 NACK so the dialer falls back to route setup at once instead of timing
		// out.
		_, _ = stream.Write([]byte{0x01}) //nolint:errcheck
		stream.Close()                    //nolint:errcheck,gosec
		return
	}
	lis, ok := lisIfc.(*skywireListener)
	if !ok {
		log.WithField("port", port).Debug("Direct app-dial: porter slot is not a skywireListener")
		_, _ = stream.Write([]byte{0x01}) //nolint:errcheck
		stream.Close()                    //nolint:errcheck,gosec
		return
	}
	// 0x00 ACK — listener found, conn is being handed in.
	if _, err := stream.Write([]byte{0x00}); err != nil {
		log.WithError(err).Debug("Direct app-dial: ack write failed")
		stream.Close() //nolint:errcheck,gosec
		return
	}
	conn := &directConn{VStream: stream, remote: stream.RemotePK()}
	// putConn queues the conn on the listener. Accept sees it is already a SkywireConn and
	// skips the nrg type assert.
	lis.putConn(&SkywireConn{Conn: conn})
	log.WithField("port", port).Debug("Direct app-dial: handed to listener")
}

// Ping dials remote `addr` via `skynet`.
func (r *SkywireNetworker) Ping(pk cipher.PubKey, addr Addr) (net.Conn, error) {
	return r.PingContext(context.Background(), pk, addr)
}

// PingContext dials remote `addr` via `skynet` with context.
func (r *SkywireNetworker) PingContext(ctx context.Context, pk cipher.PubKey, addr Addr) (net.Conn, error) {
	return r.PingContextWithOpts(ctx, pk, addr, nil)
}

// PingContextWithOpts dials addr via skynet, trying a direct vstream first when a
// transport allows it, which cuts setup from seconds to about 10ms.
func (r *SkywireNetworker) PingContextWithOpts(ctx context.Context, pk cipher.PubKey, addr Addr, opts *router.DialOptions) (net.Conn, error) {
	localPort, freePort, err := r.porter.ReserveEphemeral(ctx, nil)
	if err != nil {
		return nil, err
	}

	// ensure ports are freed on error.
	defer func() {
		if err != nil {
			freePort()
		}
	}()

	if opts == nil {
		opts = router.DefaultDialOptions()
	}

	// Skip the direct path when more than one hop is demanded. It would bypass MinHops and
	// report no hops to callers that inspect the path.
	if opts.MinHops <= 1 {
		if directConn, ok := r.tryDirectPingDial(addr, opts); ok {
			return &SkywireConn{
				Conn:     directConn,
				freePort: freePort,
			}, nil
		}
	}

	conn, err := r.r.PingRoute(ctx, pk, routing.Port(localPort), addr.Port, opts)
	if err != nil {
		return nil, err
	}

	return &SkywireConn{
		Conn:     conn,
		nrg:      conn.(*router.NoiseRouteGroup),
		freePort: freePort,
	}, nil
}

// tryDirectPingDial is tryDirectDial for pings. opts.TransportID pins that exact
// transport, since its latency is being measured.
func (r *SkywireNetworker) tryDirectPingDial(addr Addr, opts *router.DialOptions) (net.Conn, bool) {
	mux := r.appDirectMux
	if mux == nil {
		return nil, false
	}
	var stream *transport.VStream
	var dialErr error
	appName := ""
	if opts != nil {
		appName = opts.AppName
	}
	if opts != nil && opts.TransportID != (uuid.UUID{}) {
		stream, dialErr = mux.DialByTransportID(addr.PubKey, opts.TransportID)
	} else {
		stream, dialErr = mux.Dial(addr.PubKey, appName)
	}
	if dialErr != nil {
		r.log.WithField("remote", addr.PubKey.String()).
			WithError(dialErr).
			Debug("Direct ping dial: vstream dial failed, falling through to route setup")
		return nil, false
	}
	return r.finishDirectDial(stream, addr)
}

// Listen starts listening on local `addr` in the skynet.
func (r *SkywireNetworker) Listen(addr Addr) (net.Listener, error) {
	return r.ListenContext(context.Background(), addr)
}

// ListenContext starts listening on local `addr` in the skynet with context.
func (r *SkywireNetworker) ListenContext(ctx context.Context, addr Addr) (net.Listener, error) {
	const bufSize = 128

	lis := &skywireListener{
		addr:     addr,
		connsCh:  make(chan net.Conn, bufSize),
		done:     make(chan struct{}),
		freePort: nil,
	}

	ok, freePort := r.porter.Reserve(uint16(addr.Port), lis)
	if !ok {
		return nil, ErrPortAlreadyBound
	}

	lis.freePortMx.Lock()
	lis.freePort = freePort
	lis.freePortMx.Unlock()

	if r.isServing.CompareAndSwap(0, 1) {
		go func() {
			// serveRouteGroup only ever returns a non-nil error.
			if err := r.serveRouteGroup(ctx); !errors.Is(err, net.ErrClosed) {
				r.log.WithError(err).Error("serveRouteGroup stopped unexpectedly.")
			}
		}()
	}

	return lis, nil
}

// serveRouteGroup accepts and serves routes.
func (r *SkywireNetworker) serveRouteGroup(ctx context.Context) error {
	log := r.log.WithField("func", "serveRouteGroup")

	// Back off between failing accepts, reset on success, or back-to-back failed handshakes
	// busy-spin the loop (as net/http.Server.Serve does).
	const backoffMin, backoffMax = 5 * time.Millisecond, time.Second
	backoff := time.Duration(0)

	for {
		log.Debug("Awaiting to accept route group...")

		conn, err := r.r.AcceptRoutes(ctx)
		if err != nil {
			// Check if shutting down (context canceled or connection closed)
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				log.WithError(err).Debug("Stopped accepting routes.")
				return err
			}
			// A non-fatal error, such as a stale route, must not kill the accept loop. Back off so
			// repeated failures cannot busy-spin.
			if backoff == 0 {
				backoff = backoffMin
			} else if backoff *= 2; backoff > backoffMax {
				backoff = backoffMax
			}
			log.WithError(err).Warnf("Failed to accept route group, retrying in %v...", backoff)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
			continue
		}
		backoff = 0

		log.
			WithField("local", conn.LocalAddr()).
			WithField("remote", conn.RemoteAddr()).
			Debug("Accepted route group.")

		go r.serve(conn)
	}
}

// serveRG passes accepted router group to the corresponding listener.
func (r *SkywireNetworker) serve(conn net.Conn) {
	localAddr, ok := conn.LocalAddr().(routing.Addr)
	if !ok {
		r.close(conn)
		r.log.Error("wrong type of addr in accepted conn")

		return
	}

	lisIfc, ok := r.porter.PortValue(uint16(localAddr.Port))
	if !ok {
		err := ErrServiceOffline(uint16(localAddr.Port))
		r.log.Error(err)
		if ng, ok := conn.(*router.NoiseRouteGroup); ok {
			ng.SetError(err)
		}
		r.close(conn)

		return
	}

	lis, ok := lisIfc.(*skywireListener)
	if !ok {
		r.close(conn)
		r.log.Errorf("wrong type of listener on port %d", localAddr.Port)

		return
	}

	lis.putConn(conn)
}

// closeRG closes router group and logs error if any.
func (r *SkywireNetworker) close(closer io.Closer) {
	if err := closer.Close(); err != nil {
		r.log.Error(err)
	}
}

// skywireListener is a listener for skynet.
// Implements net.Listener.
type skywireListener struct {
	addr       Addr
	connsCh    chan net.Conn
	done       chan struct{} // closed by Close; connsCh never is, putConn may be sending
	freePort   func()
	freePortMx sync.RWMutex
	once       sync.Once
}

// Accept passes through a conn already wrapped as *SkywireConn by the direct path, and
// wraps route-group conns with NoiseRouteGroup.
func (l *skywireListener) Accept() (net.Conn, error) {
	var conn net.Conn
	select {
	case <-l.done:
		return nil, ErrClosedConn
	case conn = <-l.connsCh:
	}
	if sc, ok := conn.(*SkywireConn); ok {
		return sc, nil
	}
	return &SkywireConn{
		Conn: conn,
		nrg:  conn.(*router.NoiseRouteGroup),
	}, nil
}

// Close closes listener.
func (l *skywireListener) Close() error {
	l.once.Do(func() {
		l.freePortMx.RLock()
		defer l.freePortMx.RUnlock()
		l.freePort()
		close(l.done)
	})
	l.connsDrop()

	return nil
}

// Addr returns local address.
func (l *skywireListener) Addr() net.Addr {
	return l.addr
}

// putConn puts accepted conn to the listener to be later retrieved
// via `Accept`. A conn that meets a closed listener is closed.
func (l *skywireListener) putConn(conn net.Conn) {
	select {
	case <-l.done:
		_ = conn.Close() //nolint:errcheck
		return
	default:
	}
	select {
	case l.connsCh <- conn:
		// Close may have drained the queue just before this conn went in.
		select {
		case <-l.done:
			l.connsDrop()
		default:
		}
	case <-l.done:
		_ = conn.Close() //nolint:errcheck
	}
}

// connsDrop closes the conns no Accept will take from a closed listener.
func (l *skywireListener) connsDrop() {
	for {
		select {
		case conn := <-l.connsCh:
			_ = conn.Close() //nolint:errcheck
		default:
			return
		}
	}
}
