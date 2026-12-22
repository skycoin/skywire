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
	// ErrClosedConn is being returned when we are listening on a closed connection.
	// Wraps net.ErrClosed so generic accept loops that check the standard
	// sentinel (e.g. dmsgctrl.ServeListener) recognize this as terminal
	// instead of spin-logging on shutdown.
	ErrClosedConn = fmt.Errorf("listening on closed connection: %w", net.ErrClosed)
)

// SkywireNetworker implements `Networker` for skynet.
type SkywireNetworker struct {
	log       logging.FieldLogger
	r         router.Router
	porter    *netutil.Porter
	isServing atomic.Int32

	// appDirectMux carries direct-transport app dials (route ID 0).
	// When non-nil, Dial tries it first before falling back to
	// route-setup-mediated DialRoutes. Server-side: an accept loop
	// dispatches inbound streams by destination port to whichever
	// listener registered with porter. Set via SetAppDirectMux at
	// visor init time; never changes thereafter.
	appDirectMux *transport.VStreamMux
	// appDirectAccepting is set on the first SetAppDirectMux call so
	// repeated calls (or late mux replacement) don't spawn duplicate
	// accept goroutines.
	appDirectAccepting atomic.Int32
}

// directDialHandshakeTimeout bounds how long we'll wait for the
// destination visor to ack the port handshake on a direct dial.
// Direct dials should be near-instant (no setup-node round trip);
// 5s is generous and surfaces hung-server problems quickly.
const directDialHandshakeTimeout = 5 * time.Second

// NewSkywireNetworker constructs skywire networker.
func NewSkywireNetworker(l logging.FieldLogger, r router.Router) Networker {
	return &SkywireNetworker{
		log:    l,
		r:      r,
		porter: netutil.NewPorter(netutil.PorterMinEphemeral),
	}
}

// Router returns the router this networker dials through. Exposed for the
// app-server ingress paths that must reach the router for something other than
// a dial — reporting an app-decided tunnel event onto the router's mux-event
// ring — which resolve the networker exactly the way dialWithMuxRoutes does.
func (r *SkywireNetworker) Router() router.Router { return r.r }

// Dial dials remote `addr` via `skynet`.
func (r *SkywireNetworker) Dial(addr Addr) (net.Conn, error) {
	return r.DialContext(context.Background(), addr)
}

// DialContext dials remote `addr` via `skynet` with context.
func (r *SkywireNetworker) DialContext(ctx context.Context, addr Addr) (conn net.Conn, err error) {
	return r.DialContextWithOptions(ctx, addr, nil)
}

// DialContextWithOptions dials remote `addr` via `skynet` with context and custom dial options.
//
// Tries the direct-transport path first when the visor has an
// AppDirectMux configured: opens a vstream over an existing direct
// transport to addr.PubKey and writes a 2-byte port header to the
// remote's accept loop. No setup-node, no rule installation, no
// handshake-await — just the transport's own framing. Falls back to
// the legacy route-setup-mediated DialRoutes path when there's no
// direct transport, or when the direct dial fails (e.g. remote
// doesn't expose the mux yet — older build).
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
	// If the caller threaded an app name on the context (e.g.
	// RPCIngressGateway.Dial), surface it on opts so router-side
	// rg-scoped logs get tagged with app_name=<n>.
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

	// Only take the direct shortcut when the caller expressed NO routing
	// preference: min-hops <= 1 AND no explicit mux request. opts.MinHops > 1
	// means the caller wants intermediates (direct is 0 hops).
	//
	// opts.MuxRoutes is now purely per-dial. An explicit --mux N means "form a
	// route group", so the shortcut is skipped; unset means "take the fast
	// path". There is no visor-global mux_routes any more: as a global it only
	// ever removed the fast path from every dial on the visor, including the
	// --direct ones that exist to avoid route setup entirely, which is the
	// opposite of a routing preference. Route count is a property of one dial.
	//
	// min_hops stays global, because it IS a visor-wide property: enough hops
	// keeps an intermediate from learning the true source and destination
	// rather than just its neighbors. That is why min-hops is read through the
	// router — opts.MinHops == 0 means "inherit Config.MinHops", so testing
	// opts alone let a VPN client configured for min_hops=3 take this shortcut
	// and get a single direct hop, bypassing the privacy constraint before
	// route setup was ever reached. A session CARRIER dial is the one thing it
	// does not apply to; see appnet.WithCarrierDial.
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

// dialLocal is the 0-hop direct dial over a transport to a peer on the local
// network, which it makes when there is none. It honors min-hops like the
// shortcut, so a visor set to route through others never takes it.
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

// directShortcutEligible reports whether a dial with these opts may take the
// 0-hop AppDirectMux shortcut (bypassing route-group setup). It is eligible
// only when the caller expressed NO routing preference:
//
//   - min-hops <= 1 (the caller isn't demanding intermediates), AND
//   - opts.MuxRoutes == 0 (UNSET — "take the fast path"). An explicit per-dial
//     `--mux N` means "form a route group, even a single-route one", so it
//     skips the shortcut. This is per-dial only; there is no visor-global
//     mux_routes.
//   - carrier == false. A session-carrier dial is exempt from min_hops
//     entirely (appnet.WithCarrierDial): its destination is the peer that will
//     carry the session, which knows whose it is regardless, so hops buy no
//     privacy and cost the bootstrap.
func (r *SkywireNetworker) directShortcutEligible(opts *router.DialOptions, carrier bool) bool {
	// An adoption re-points an existing route group; there is no shortcut to it.
	if opts.MuxRoutes != 0 || opts.AdoptReservePort != 0 {
		return false
	}
	// Not expressible as a per-dial min-hops value: EffectiveMinHops takes the
	// MAX of the visor-global floor and any per-dial number, so a lower one is
	// ignored.
	if carrier {
		return true
	}
	return r.r.EffectiveMinHops(opts) <= 1
}

// DialPacketContext implements PacketNetworker — it opens a faithful-UDP
// (#2607) datagram conn to addr. The dial goes through route setup with
// Datagram intent, which builds a DatagramRouteGroup sibling over the
// reliable route; the returned conn wraps that sibling and keeps the
// reliable route alive (closing the packet conn tears the route down and
// frees the local port).
//
// The remote port must also be in datagram mode (the accept side must
// have called RegisterDatagramPort) or the dial fails — both ends opt in
// locally, there is no wire negotiation.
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
	// Datagram routes go through route setup (the sibling is built in
	// saveRouteGroupRules). The AppDirectMux shortcut + mux fan-out are
	// not supported for datagrams yet, so don't take the direct path and
	// leave MuxRoutes at its single-route default. DialRoutesDatagram
	// forces opts.Datagram = true.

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

// skywirePacketConn is the faithful-UDP conn handed to apps via
// DialPacket. It IS the DatagramRouteGroup (ReadFrom/WriteTo/MaxPayload/
// InboundDropped/AEADAuthFailures all promoted) but owns two extra
// resources whose lifetimes are tied to it: the reliable route the
// sibling rides on, and the reserved local port.
type skywirePacketConn struct {
	*router.DatagramRouteGroup
	reliable  net.Conn
	freePort  func()
	closeOnce sync.Once
}

// Close tears the whole datagram conn down: the sibling, then the
// reliable route (whose ClosePacket reaps the peer's sibling too), then
// the local port. Idempotent.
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

// tryDirectDial attempts to dial `addr` via the AppDirectMux. Returns
// (conn, true) on success or (nil, false) on any failure — the caller
// then falls back to the route-setup path. Any error is logged at
// debug level since the fallback is the load-bearing path; we don't
// want to surface a noisy error every time direct happens not to be
// available.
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

// finishDirectDial completes the port-handshake portion of a direct
// vstream dial. Split out from tryDirectDial so the ping path
// (tryDirectPingDial) can pin to a specific transport via
// DialByTransportID and then reuse the same handshake.
//
// Wire protocol on the stream:
//
//	client → server: 2-byte BE destination port
//	server → client: 1 ack byte (0x00 = listener found,
//	                              0x01 = no listener on that port)
//
// The ack lets us detect "older remote without AppDirect support"
// — those visors silently ignore unrecognized packet types, so the
// SYN is dropped on their side and our ack read times out. Either
// way, on no-ack we close and let the caller fall through to the
// route-setup path.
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

// readWithTimeout reads len(buf) bytes from r within d, since
// VStream doesn't natively support read deadlines. Goroutine leaks
// on timeout are bounded — the caller closes the stream after a
// timeout, which causes the in-flight Read to return io.EOF and
// the goroutine to exit.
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

// directConn wraps a transport vstream as a net.Conn for the app
// layer. VStream itself provides Read / Write / Close / RemotePK;
// directConn fills in the remaining net.Conn surface (addrs +
// deadlines). Apps that introspect LocalAddr / RemoteAddr only do
// so on route-based conns, so the addr stubs are minimal.
type directConn struct {
	*transport.VStream
	remote cipher.PubKey
}

func (c *directConn) LocalAddr() net.Addr                { return Addr{Net: TypeSkynet} }
func (c *directConn) RemoteAddr() net.Addr               { return Addr{Net: TypeSkynet, PubKey: c.remote} }
func (c *directConn) SetDeadline(_ time.Time) error      { return nil }
func (c *directConn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *directConn) SetWriteDeadline(_ time.Time) error { return nil }
func (c *directConn) RemotePK() cipher.PubKey            { return c.remote }

// SetAppDirectMux installs the visor's AppDirectMux on this
// networker and starts the accept loop that dispatches inbound
// direct-dial streams to listeners by destination port. Safe to call
// once at visor init; repeated calls are no-ops after the loop is
// running.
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

// serveDirectMux runs the inbound accept loop for direct-dial
// vstreams. For each accepted stream, reads the 2-byte destination
// port, looks up the corresponding listener via the porter, and
// hands the connection in. Streams whose port has no listener are
// closed.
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

// handleDirectStream reads the port header, finds the matching
// listener, and feeds the conn in. Errors are logged at debug; on
// any failure the stream is closed.
func (r *SkywireNetworker) handleDirectStream(stream *transport.VStream) {
	log := r.log.WithField("remote", stream.RemotePK().String())
	hdr := make([]byte, 2)
	// Bound the port-header read with our own goroutine timer since
	// VStream doesn't support read deadlines. Worst case a stuck
	// client just leaks one goroutine; a misbehaving peer can't
	// stall us further since we close the stream below.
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
		// Send 0x01 NACK so the dialer doesn't time out waiting for
		// an ack that never comes; lets it fall through to the
		// route-setup path immediately.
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
	// putConn channels the conn into the listener's accept queue;
	// SkywireNetworker.serve isn't used on this path because we
	// already know the destination port (no LocalAddr lookup needed).
	// Accept will detect the pre-wrapped SkywireConn and skip the
	// nrg type-assert that the route-based path needs.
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

// PingContextWithOpts dials remote `addr` via `skynet` with context and custom dial options.
//
// Direct-transport bypass: when an AppDirectMux is configured and
// either (a) opts.TransportID names a transport to the peer or
// (b) any non-DMSG transport to the peer exists, try a vstream
// over that transport BEFORE falling back to the RSN-mediated
// PingRoute. Same mechanism that DialContextWithOptions uses for
// regular app dials. Cuts ping setup time from ~1-7s (RSN
// round-trip over dmsg) down to ~10ms (transport handshake only)
// — the difference shows up directly in `ping tree`'s setup-phase
// column when the operator and peer are both direct-transport
// reachable. Falls back transparently on no-direct-transport,
// no-mux, or older-peer-doesn't-support-AppDirect.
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

	// Skip the direct-vstream shortcut when the caller has demanded a
	// multi-hop path (mux-bw --min-hops 2, etc.). Without this guard
	// the direct dial sneaks past router.DialRoutes' MinHops
	// enforcement, defeating the constraint silently. Also note:
	// the direct path returns a SkywireConn with nrg=nil, which
	// makes RouteHopDetails() come back empty — so anything that
	// later inspects the chosen path (mux-bw's MuxRouteEstablished
	// .Hops field, ping tree's per-row hop list) would see no
	// hops. Forcing the route-setup path keeps both pieces honest.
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

// tryDirectPingDial is the ping-flavor of tryDirectDial. When the
// caller has a specific transport in mind (opts.TransportID, set
// by `ping tree` measurements), pins the vstream to that transport
// — matters because the caller is trying to measure the latency
// of *that exact* transport, not "any direct one." When
// opts.TransportID is unset, picks any non-DMSG transport to the
// peer, same as the regular app-dial path.
//
// The port handshake and ack semantics are identical to
// tryDirectDial — see that function's comment for the wire protocol.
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

	// Exponential backoff between successive non-fatal accept failures, reset on
	// success. AcceptRoutes returns as soon as the setup node delivers an inbound
	// route-setup; when those arrive back-to-back and each fails the noise
	// handshake (a stale route, or a peer only reachable over a flaky webrtc/swtr
	// transport — the common case on a NAT'd browser wasm visor), the old bare
	// `continue` spun this loop with no pause, pegging the single-threaded wasm
	// runtime's scheduler (observed on the in-tab visor: bursts of findRunnable/
	// checkTimers churn while route-setups churned against a slow route finder).
	// Same proven pattern as net/http.Server.Serve's Accept-error backoff.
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
			// Non-fatal error (e.g., missing transport for a stale route).
			// Log and continue accepting — don't kill the accept loop — but back
			// off so a persistently-failing stream of accepts can't busy-spin.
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

// Accept accepts incoming connection. If the conn is already a
// *SkywireConn (direct app-dial path pre-wrapped it), pass it
// through; otherwise it's a route-group conn that still needs the
// NoiseRouteGroup wrap.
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
