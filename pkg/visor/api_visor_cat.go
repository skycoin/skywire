// Package visor pkg/visor/api_visor_cat.go c3-vis-core
// VisorCat splices a remote dmsg or skynet stream to a 127.0.0.1 listener for the CLI, so
// bytes skip RPC. It is one-shot so streams cannot interleave.
package visor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// Loopback wait and remote dial or accept bounds, short for dial and long for listen since
// operators wait for a peer.
const (
	visorCatDefaultDialTimeout   = 60 * time.Second
	visorCatDefaultListenTimeout = 5 * time.Minute
)

// VisorCat opens or accepts a remote stream and returns the loopback to dial. Splicing runs
// in the background so the RPC returns at once.
func (v *Visor) VisorCat(req visorapi.VisorCatRequest) (*visorapi.VisorCatResponse, error) {
	transport := req.Transport
	if transport == "" {
		transport = visorapi.VisorCatTransportDmsg
	}
	switch transport {
	case visorapi.VisorCatTransportDmsg, visorapi.VisorCatTransportSkynet, visorapi.VisorCatTransportAuto:
	default:
		return nil, fmt.Errorf("VisorCat: bad transport %q (want %q, %q or %q)",
			transport, visorapi.VisorCatTransportDmsg, visorapi.VisorCatTransportSkynet, visorapi.VisorCatTransportAuto)
	}
	if req.Port == 0 {
		return nil, errors.New("VisorCat: port required")
	}

	switch req.Mode {
	case visorapi.VisorCatModeDial:
		return v.visorCatDial(req, transport)
	case visorapi.VisorCatModeListen:
		return v.visorCatListen(req, transport)
	default:
		return nil, fmt.Errorf("VisorCat: bad mode %q (want %q or %q)",
			req.Mode, visorapi.VisorCatModeDial, visorapi.VisorCatModeListen)
	}
}

// visorCatDial dials the remote first so errors reach the RPC caller, then listens on
// loopback for the CLI.
func (v *Visor) visorCatDial(req visorapi.VisorCatRequest, transport string) (*visorapi.VisorCatResponse, error) {
	if req.RemotePK.Null() {
		return nil, errors.New("VisorCat: remote_pk required in dial mode")
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = visorCatDefaultDialTimeout
	}

	// Cancel the dial ctx right after the dial, not by defer. A cancel after the splice starts
	// can leave the stream dead.
	dialCtx, dialCancel := context.WithTimeout(context.Background(), timeout)
	remote, used, err := v.dialCatRemote(dialCtx, transport, req.RemotePK, req.Port, req.Routes)
	dialCancel()
	if err != nil {
		return nil, fmt.Errorf("VisorCat: dial %s %s:%d: %w",
			transport, req.RemotePK, req.Port, err)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = remote.Close() //nolint:errcheck
		return nil, fmt.Errorf("VisorCat: loopback listen: %w", err)
	}

	go func() {
		defer lis.Close() //nolint:errcheck
		// Bound the wait for the CLI's loopback dial in case the client is wedged.
		acceptCtx, acceptCancel := context.WithTimeout(context.Background(), timeout)
		defer acceptCancel()
		local, accErr := acceptOne(acceptCtx, lis)
		if accErr != nil {
			_ = remote.Close() //nolint:errcheck
			v.log.WithError(accErr).Debug("VisorCat: loopback accept failed")
			return
		}
		_ = splice(local, remote) //nolint:errcheck // best-effort splice; conn lifecycle owned by caller
	}()

	return &visorapi.VisorCatResponse{LocalAddr: lis.Addr().String(), Transport: used}, nil
}

// visorCatListen binds both dmsg and skynet listeners, ignoring transport, and splices the
// first authorized stream to loopback.
func (v *Visor) visorCatListen(req visorapi.VisorCatRequest, transport string) (*visorapi.VisorCatResponse, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = visorCatDefaultListenTimeout
	}

	wl := v.dmsgWL
	if wl == nil {
		return nil, errors.New("VisorCat: whitelist not initialized (dmsgpty disabled in config)")
	}

	listenCtx, listenCancel := context.WithCancel(context.Background())
	dmsgLis, skyLis, err := v.openCatListener(listenCtx, req.Port)
	if err != nil {
		listenCancel()
		return nil, fmt.Errorf("VisorCat: listen :%d: %w", req.Port, err)
	}
	_ = transport // listen binds both transports; flag is informational only

	loopLis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		listenCancel()
		if dmsgLis != nil {
			_ = dmsgLis.Close() //nolint:errcheck
		}
		if skyLis != nil {
			_ = skyLis.Close() //nolint:errcheck
		}
		return nil, fmt.Errorf("VisorCat: loopback listen: %w", err)
	}

	go func() {
		defer listenCancel()
		defer loopLis.Close() //nolint:errcheck
		// Always close listeners on exit, or the port stays "already occupied" after the CLI gives
		// up.
		defer func() {
			if dmsgLis != nil {
				_ = dmsgLis.Close() //nolint:errcheck
			}
			if skyLis != nil {
				_ = skyLis.Close() //nolint:errcheck
			}
		}()

		acceptCtx, acceptCancel := context.WithTimeout(context.Background(), timeout)
		defer acceptCancel()

		// Accept the CLI's loopback first, so a CLI that gives up can cancel the remote accept.
		local, err := acceptOne(acceptCtx, loopLis)
		if err != nil {
			v.log.WithError(err).Debug("VisorCat: loopback accept failed")
			return
		}

		// Read from the CLI while waiting. Keep early bytes for the splice, treat EOF as half-close
		// and cancel only on a hard error.
		type sniffResult struct {
			b   byte
			has bool
			err error
		}
		sniffCh := make(chan sniffResult, 1)
		stopSniff := make(chan struct{})
		go func() {
			var buf [1]byte
			for {
				_ = local.SetReadDeadline(time.Now().Add(500 * time.Millisecond)) //nolint:errcheck
				n, rerr := local.Read(buf[:])
				if n > 0 {
					sniffCh <- sniffResult{b: buf[0], has: true}
					return
				}
				if rerr != nil {
					if ne, ok := rerr.(net.Error); ok && ne.Timeout() {
						select {
						case <-stopSniff:
							sniffCh <- sniffResult{}
							return
						default:
							continue
						}
					}
					// EOF may be a CloseWrite from a live CLI, so keep waiting for the remote.
					if errors.Is(rerr, io.EOF) {
						<-stopSniff
						sniffCh <- sniffResult{}
						return
					}
					// Hard error (RST, EPIPE, ErrClosed): CLI gone.
					sniffCh <- sniffResult{err: rerr}
					return
				}
			}
		}()

		// Race remote-accept against sniffer-signals-close.
		type remoteResult struct {
			conn net.Conn
			err  error
		}
		remoteCh := make(chan remoteResult, 1)
		go func() {
			c, e := acceptCatRemote(acceptCtx, wl, dmsgLis, skyLis, v.log)
			remoteCh <- remoteResult{conn: c, err: e}
		}()

		var (
			remote  net.Conn
			pending []byte
		)
	awaitRemote:
		for {
			select {
			case r := <-remoteCh:
				if r.err != nil {
					_ = local.Close() //nolint:errcheck
					close(stopSniff)
					<-sniffCh
					v.log.WithError(r.err).Debug("VisorCat: remote accept failed")
					return
				}
				remote = r.conn
				close(stopSniff)
				s := <-sniffCh
				if s.err != nil {
					// CLI gave up between remote-arrival and sniff-stop;
					// rare race. Tear down remote too.
					_ = remote.Close() //nolint:errcheck
					_ = local.Close()  //nolint:errcheck
					return
				}
				if s.has {
					pending = []byte{s.b}
				}
				break awaitRemote
			case s := <-sniffCh:
				if s.err != nil {
					// CLI closed local before remote arrived; cancel
					// remote-wait so the listeners get torn down now.
					acceptCancel()
					_ = local.Close() //nolint:errcheck
					r := <-remoteCh
					if r.conn != nil {
						// Race: remote arrived between our cancel
						// and acceptCatRemote noticing. Don't leak it.
						_ = r.conn.Close() //nolint:errcheck
					}
					return
				}
				if s.has {
					// CLI sent a byte while we were sniffing. Hold it
					// and keep waiting for remote — restart sniffer.
					pending = []byte{s.b}
					go func() {
						var buf [1]byte
						for {
							_ = local.SetReadDeadline(time.Now().Add(500 * time.Millisecond)) //nolint:errcheck
							n, rerr := local.Read(buf[:])
							if n > 0 {
								sniffCh <- sniffResult{b: buf[0], has: true}
								return
							}
							if rerr != nil {
								if ne, ok := rerr.(net.Error); ok && ne.Timeout() {
									select {
									case <-stopSniff:
										sniffCh <- sniffResult{}
										return
									default:
										continue
									}
								}
								sniffCh <- sniffResult{err: rerr}
								return
							}
						}
					}()
					// Loop for more bytes, which accumulate in pending.
					continue
				}
			}
		}

		// Clear deadline so splice reads block normally.
		_ = local.SetReadDeadline(time.Time{}) //nolint:errcheck

		// Drain pending sniff bytes into remote first, then splice.
		if len(pending) > 0 {
			if _, werr := remote.Write(pending); werr != nil {
				_ = local.Close()  //nolint:errcheck
				_ = remote.Close() //nolint:errcheck
				v.log.WithError(werr).Debug("VisorCat: drain sniff to remote failed")
				return
			}
		}
		// The CLI's stdin is often empty, so half-close or the early EOF tears down the pair before
		// inbound data arrives.
		_ = spliceHalfClose(local, remote) //nolint:errcheck // best-effort splice; conn lifecycle owned by caller
	}()

	return &visorapi.VisorCatResponse{LocalAddr: loopLis.Addr().String()}, nil
}

// dialCatRemote opens the remote stream for dial mode and returns the network
// it went over. Auto tries skynet for up to 5 seconds, then dmsg.
func (v *Visor) dialCatRemote(ctx context.Context, transport string, rPK cipher.PubKey, port uint16, routes int) (net.Conn, string, error) {
	if transport != visorapi.VisorCatTransportAuto {
		conn, err := v.dialCatTransport(ctx, transport, rPK, port, routes)
		return conn, transport, err
	}
	skynetDial := func(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
		_ = v.ensureDirectTransport(ctx, pk) //nolint:errcheck // best effort, the dial reports a real miss
		return v.dialCatTransport(ctx, visorapi.VisorCatTransportSkynet, pk, port, routes)
	}
	dmsgDial := func(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
		return v.dialCatTransport(ctx, visorapi.VisorCatTransportDmsg, pk, port, routes)
	}
	return dialSkynetFirst(ctx, "cat", rPK, port, skynetDial, dmsgDial)
}

// dialCatTransport opens a remote stream. With routes > 1 on skynet the router muxes N
// routes behind one ordered net.Conn.
func (v *Visor) dialCatTransport(ctx context.Context, transport string, rPK cipher.PubKey, port uint16, routes int) (net.Conn, error) {
	switch transport {
	case visorapi.VisorCatTransportDmsg:
		if err := v.mustWaitDmsgReady(); err != nil {
			return nil, err
		}
		return v.dmsgC.DialStream(ctx, dmsg.Addr{PK: rPK, Port: port})
	case visorapi.VisorCatTransportSkynet:
		nw, err := appnet.ResolveNetworker(appnet.TypeSkynet)
		if err != nil {
			return nil, fmt.Errorf("skynet networker not registered: %w", err)
		}
		addr := appnet.Addr{
			Net:    appnet.TypeSkynet,
			PubKey: rPK,
			Port:   routing.Port(port),
		}
		// Only the concrete SkywireNetworker takes dial options, needed for routes > 1.
		if routes > 1 {
			if sw, ok := nw.(*appnet.SkywireNetworker); ok {
				opts := router.DefaultDialOptions()
				opts.MuxRoutes = routes
				return sw.DialContextWithOptions(ctx, addr, opts)
			}
			// Another networker, such as a test mock, gets a single-route dial.
		}
		return appnet.DialContext(ctx, addr)
	}
	return nil, fmt.Errorf("unsupported transport %q", transport)
}

// openCatListener binds dmsg and skynet listeners on port. Either may be nil, and it errors
// only if both fail.
func (v *Visor) openCatListener(ctx context.Context, port uint16) (net.Listener, net.Listener, error) {
	var (
		dmsgLis net.Listener
		skyLis  net.Listener
		dmsgErr error
		skyErr  error
	)

	if err := v.mustWaitDmsgReady(); err != nil {
		dmsgErr = err
	} else {
		lis, err := v.dmsgC.Listen(port)
		if err != nil {
			dmsgErr = fmt.Errorf("dmsg listen: %w", err)
		} else {
			dmsgLis = lis
		}
	}

	if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err != nil {
		skyErr = fmt.Errorf("skynet networker not registered: %w", err)
	} else {
		lis, err := appnet.ListenContext(ctx, appnet.Addr{
			Net:    appnet.TypeSkynet,
			PubKey: v.conf.PK,
			Port:   routing.Port(port),
		})
		if err != nil {
			skyErr = fmt.Errorf("skynet listen: %w", err)
		} else {
			skyLis = lis
		}
	}

	if dmsgLis == nil && skyLis == nil {
		return nil, nil, fmt.Errorf("neither transport could bind :%d (dmsg: %v; skynet: %v)", port, dmsgErr, skyErr)
	}
	// One transport is enough, so log a partial failure only at debug.
	if dmsgLis == nil {
		v.log.WithError(dmsgErr).Debugf("VisorCat: dmsg listener on :%d not bound", port)
	}
	if skyLis == nil {
		v.log.WithError(skyErr).Debugf("VisorCat: skynet listener on :%d not bound", port)
	}
	return dmsgLis, skyLis, nil
}

// acceptCatRemote returns the first conn from either listener whose peer wl allows, closing
// others until ctx expires.
func acceptCatRemote(ctx context.Context, wl pty.Whitelist, dmsgLis, skyLis net.Listener, log logging.FieldLogger) (net.Conn, error) {
	type acceptResult struct {
		conn net.Conn
		err  error
	}
	// Buffered enough for both listeners to push without blocking.
	results := make(chan acceptResult, 2)

	var wg sync.WaitGroup
	spawn := func(lis net.Listener) {
		if lis == nil {
			return
		}
		wg.Go(func() {
			for {
				conn, err := lis.Accept()
				if err != nil {
					select {
					case results <- acceptResult{err: err}:
					case <-ctx.Done():
					}
					return
				}
				rPK, ok := remotePK(conn.RemoteAddr())
				if !ok {
					_ = conn.Close() //nolint:errcheck
					continue
				}
				allowed, wlErr := wl.Get(rPK)
				if wlErr != nil || !allowed {
					if log != nil {
						log.WithField("remote_pk", rPK.String()).
							Warn("VisorCat: peer rejected by whitelist")
					}
					_ = conn.Close() //nolint:errcheck
					continue
				}
				select {
				case results <- acceptResult{conn: conn}:
				case <-ctx.Done():
					_ = conn.Close() //nolint:errcheck
				}
				return
			}
		})
	}
	spawn(dmsgLis)
	spawn(skyLis)

	select {
	case r := <-results:
		// Drain any straggler accept result so its goroutine exits.
		go func() {
			wg.Wait()
		}()
		if r.err != nil {
			return nil, r.err
		}
		return r.conn, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// acceptOne accepts one conn, closing lis on ctx cancel to unblock Accept.
func acceptOne(ctx context.Context, lis net.Listener) (net.Conn, error) {
	type acceptResult struct {
		conn net.Conn
		err  error
	}
	ch := make(chan acceptResult, 1)
	go func() {
		conn, err := lis.Accept()
		ch <- acceptResult{conn: conn, err: err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-ctx.Done():
		_ = lis.Close() //nolint:errcheck
		// Drain so the goroutine doesn't leak.
		r := <-ch
		if r.conn != nil {
			_ = r.conn.Close() //nolint:errcheck
		}
		return nil, ctx.Err()
	}
}

// splice copies both ways and closes both on the first EOF, for the dial side. It returns
// the first non-EOF error.
func splice(a, b net.Conn) error {
	var (
		once    sync.Once
		closeFn = func() {
			_ = a.Close() //nolint:errcheck
			_ = b.Close() //nolint:errcheck
		}
	)
	type copyResult struct{ err error }
	done := make(chan copyResult, 2)
	go func() {
		_, err := io.Copy(a, b)
		once.Do(closeFn)
		done <- copyResult{err: err}
	}()
	go func() {
		_, err := io.Copy(b, a)
		once.Do(closeFn)
		done <- copyResult{err: err}
	}()
	first := <-done
	<-done
	if first.err == nil || errors.Is(first.err, io.EOF) || errors.Is(first.err, net.ErrClosed) {
		return nil
	}
	return first.err
}

// closeWriter is the half-close interface of TCP and Unix conns, which dmsg and appnet conns
// lack.
type closeWriter interface {
	CloseWrite() error
}

// spliceHalfClose is splice for listen mode, using CloseWrite or waiting for both EOFs. Two
// dmsg conns with empty stdin would hang.
func spliceHalfClose(a, b net.Conn) error {
	type copyResult struct{ err error }
	done := make(chan copyResult, 2)
	go func() {
		_, err := io.Copy(a, b)
		// Half-close a, so the reverse direction can still drain.
		if cw, ok := a.(closeWriter); ok {
			_ = cw.CloseWrite() //nolint:errcheck
		}
		done <- copyResult{err: err}
	}()
	go func() {
		_, err := io.Copy(b, a)
		if cw, ok := b.(closeWriter); ok {
			_ = cw.CloseWrite() //nolint:errcheck
		}
		done <- copyResult{err: err}
	}()
	r1 := <-done
	r2 := <-done
	_ = a.Close() //nolint:errcheck
	_ = b.Close() //nolint:errcheck
	for _, r := range []copyResult{r1, r2} {
		if r.err != nil && !errors.Is(r.err, io.EOF) && !errors.Is(r.err, net.ErrClosed) {
			return r.err
		}
	}
	return nil
}
