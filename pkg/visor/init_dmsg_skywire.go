// Package visor pkg/visor/init_dmsg_skywire.go c3-vis-core
// the dmsgpty Host over skynet routes.
//
// Lives in pkg/visor (not pkg/dmsg/dmsgpty) because pkg/app/appnet
// imports are visor-tier — pushing them down into the dmsgpty
// package would invert the layering. The dmsgpty package keeps its
// generic StreamDialer / PKExtractor interfaces (Phase 1/2); this
// file bridges them to appnet.SkywireNetworker on the visor side.
//
// Phase 3 effect: the dmsgpty Host gains a parallel listener on
// appnet.SkywireNetworker AND its MultiDialer chain prepends a
// skynet strategy. `cli dmsg pty start` now rides the visor's
// already-negotiated transports first; on miss (no route, remote
// not exposing skynet listener) the chain falls through to the
// existing dmsg strategy. Backward-compat: every dmsg-only deploy
// keeps working unchanged because dmsg is the chain's last entry.
package visor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skynet"
)

// skywireDialer is a pty.StreamDialer backed by the visor's
// SkywireNetworker. Each DialStream opens a fresh skynet conn to
// the remote's dmsgpty listen-port (DefaultPort by convention).
//
// Resolving the networker lazily (per call, not at construction) is
// intentional: ResolveNetworker reads a global registry that may
// not yet be populated when initDmsg runs. By the time the first
// pty.ExecRemote actually fires the resolver is wired, so this
// adapter just returns a "no skywire networker" error in the
// pre-init window and the MultiDialer falls through to dmsg —
// matching the behavior we'd want anyway.
//
// ensureTransport, when set, is called before the skynet dial to
// establish a direct transport to the peer if none exists, so skynet
// has a real route to dial over instead of failing and dropping the
// caller to the raw-dmsg relay fallback. A co-located peer gets a
// direct stcpr transport (zero dmsg-server relay), matching what an
// operator would otherwise do by hand with `tp add --type stcpr`. It
// runs under the dial's ctx. Its failure (peer not directly reachable,
// or a standalone dmsgpty-host that cannot peer a transport) does not
// stop the dial, but it is part of the error when the dial fails too.
type skywireDialer struct {
	ensureTransport func(context.Context, cipher.PubKey) error
}

// DialStream resolves the skynet networker on every call and dials
// pk:port over it. Failure surfaces a wrapped error so the
// MultiDialer's joined-error output identifies skynet as the
// strategy that failed.
func (d skywireDialer) DialStream(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	var tpErr error
	if d.ensureTransport != nil {
		tpCtx, cancel := ensureTransportContext(ctx)
		tpErr = d.ensureTransport(tpCtx, pk)
		cancel()
	}
	conn, err := d.dialSkynet(ctx, pk, port)
	if err != nil && tpErr != nil {
		return nil, fmt.Errorf("no direct transport: %v; skynet: %w", tpErr, err)
	}
	return conn, err
}

// directAttemptShare divides a dial's time: the direct transport attempt gets
// 1/directAttemptShare of it, and the skynet route dial through other visors
// keeps the rest for when that attempt fails.
const directAttemptShare = 3

// ensureTransportContext bounds the direct transport attempt of a dial with a
// deadline to its share of the time left.
func ensureTransportContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Until(deadline)/directAttemptShare)
}

func (d skywireDialer) dialSkynet(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	n, err := appnet.ResolveNetworker(appnet.TypeSkynet)
	if err != nil {
		return nil, fmt.Errorf("skywire: networker unavailable: %w", err)
	}
	sn, ok := n.(*appnet.SkywireNetworker)
	if !ok {
		return nil, errors.New("skywire: resolved networker is not SkywireNetworker")
	}
	return sn.DialContextWithOptions(ctx, appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: pk,
		Port:   routing.Port(port),
	}, nil)
}

// skywireConnPK is the pty.PKExtractor for conns accepted by
// the SkywireNetworker listener. Reaches into RemoteAddr() to pull
// the remote PK. The accepted conn type is always *appnet.SkywireConn,
// but the EMBEDDED net.Conn's RemoteAddr() varies by path:
//
//   - direct-dial path (tryDirectDial): inner is *directConn which
//     returns appnet.Addr.
//   - route-group path (DialRoutes → NoiseRouteGroup): inner returns
//     routing.Addr (via RouteGroup.RemoteAddr → RouteDescriptor.Src).
//
// Both carry a PubKey field. Accept either shape; reject anything
// else so foreign listeners can't sneak past the whitelist gate.
// Pre-fix this function only recognized appnet.Addr, which meant
// every route-group-backed dmsgpty skynet conn was silently
// rejected at the extractor — including self-dial, since loopback
// to own PK has no direct transport and falls into DialRoutes.
func skywireConnPK(conn net.Conn) (cipher.PubKey, bool) {
	switch addr := conn.RemoteAddr().(type) {
	case appnet.Addr:
		return addr.PubKey, true
	case routing.Addr:
		return addr.PubKey, true
	default:
		return cipher.PubKey{}, false
	}
}

// startSkywirePtyListener opens an appnet listener on (localPK,
// port) over the skynet networker and serves dmsgpty over it.
// Mirror of pty.ListenAndServe but on the skynet path; runs in its
// own goroutine alongside the dmsg listener.
//
// The skynet networker is registered during initRouter, which may
// run AFTER initDmsg invokes us here. We can't gate the wire-up on
// "networker present now" — that'd silently drop the entire skynet
// pty listener for the lifetime of the process whenever init steps
// ran in this order. Instead, spawn a goroutine that polls until
// the networker registers (using the same backoff as
// goServeSkynetMirror in dual_listen.go), then binds + serves. If
// ctx cancels before the networker shows up the goroutine exits
// cleanly.
//
// Returns a func that cancels + waits for the serve goroutine.
func startSkywirePtyListener(ctx context.Context, pty *pty.Host, localPK cipher.PubKey, port uint16, runtimeErrors chan<- error) func() error {
	serveCtx, cancel := context.WithCancel(ctx)
	wg := new(sync.WaitGroup)
	wg.Add(1)

	log := logging.MustGetLogger("dmsgpty_skynet")

	go func() {
		defer wg.Done()

		if !waitForSkynetNetworker(serveCtx) {
			return // ctx canceled before networker registered
		}

		n, err := appnet.ResolveNetworker(appnet.TypeSkynet)
		if err != nil {
			log.WithError(err).Warn("dmsgpty skynet: resolve networker failed after wait")
			return
		}
		sn, ok := n.(*appnet.SkywireNetworker)
		if !ok {
			log.Warn("dmsgpty skynet: resolved networker is not SkywireNetworker")
			return
		}

		lis, err := sn.Listen(appnet.Addr{
			Net:    appnet.TypeSkynet,
			PubKey: localPK,
			Port:   routing.Port(port),
		})
		if err != nil {
			// Listen failure is non-fatal — dmsg listener still works.
			select {
			case runtimeErrors <- fmt.Errorf("skywire dmsgpty Listen: %w", err):
			default:
			}
			return
		}

		log.WithField("port", port).Info("dmsgpty skynet listener bound")

		if err := pty.ListenAndServeNet(serveCtx, lis, skywireConnPK); err != nil {
			select {
			case runtimeErrors <- fmt.Errorf("skywire dmsgpty serve: %w", err):
			default:
			}
		}
	}()

	return func() error {
		cancel()
		wg.Wait()
		return nil
	}
}

// buildDmsgptyDialer returns the MultiDialer used by the visor's
// dmsgpty Host. Order: skywire first (transport-aware), dmsg last
// (fallback). Skywire failures fall through to dmsg via
// MultiDialer's strategy-walk semantics so an operator with no
// skynet route to the target peer keeps the historical behavior.
// The skynet attempt gives up after skynet.DefaultSkynetWait.
//
// Future strategies (stcpr, sudpr, direct-TCP) prepend or splice in
// here without revisiting any other call site.
//
// ensureTransport is the visor's ensureDirectTransport (or nil in
// contexts without a transport manager, e.g. tests): threaded into
// the skynet strategy so it auto-establishes a direct transport
// before dialing.
func buildDmsgptyDialer(dmsgC *dmsg.Client, ensureTransport func(context.Context, cipher.PubKey) error) pty.StreamDialer {
	return pty.MultiDialer{
		skynetWaitDialer{
			dialer:  skywireDialer{ensureTransport: ensureTransport},
			wait:    skynet.DefaultSkynetWait,
			service: "pty",
		},
		pty.NewDmsgDialer(dmsgC),
	}
}

// skynetWaitDialer gives up on dialer after wait, so the next strategy runs
// no later than that when no skynet route comes up. service names the caller
// in the fallback log line.
type skynetWaitDialer struct {
	dialer  pty.StreamDialer
	wait    time.Duration
	service string
}

type dialStreamResult struct {
	conn net.Conn
	err  error
}

// DialStream returns the skynet conn, or an error once wait has passed. A
// dial that finishes later is closed.
func (d skynetWaitDialer) DialStream(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	done := make(chan dialStreamResult, 1)
	go func() {
		conn, err := d.dialer.DialStream(ctx, pk, port)
		done <- dialStreamResult{conn, err}
	}()
	timer := time.NewTimer(d.wait)
	defer timer.Stop()
	log := logging.MustGetLogger("skynet_first").WithField("pk", pk.String()).WithField("port", port)
	select {
	case r := <-done:
		if r.err != nil {
			log.Infof("Using dmsg for this %s: skynet dial failed: %v", d.service, r.err)
			return nil, r.err
		}
		log.Debugf("Reached the %s over skynet", d.service)
		return r.conn, nil
	case <-timer.C:
		go func() {
			if r := <-done; r.err == nil {
				_ = r.conn.Close() //nolint:errcheck
			}
		}()
		log.Infof("Using dmsg for this %s: no skynet route within %s", d.service, d.wait)
		return nil, fmt.Errorf("skywire: no skynet route within %s", d.wait)
	}
}
