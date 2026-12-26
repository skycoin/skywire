// Package visor pkg/visor/init_dmsg_skywire.go c3-vis-core
// Gives the dmsgpty Host a skynet listener and skywire-first dialing. It lives in
// pkg/visor to keep appnet out of pkg/dmsg/dmsgpty.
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

// skywireDialer is a pty.StreamDialer over skynet, resolving the networker per call.
// ensureTransport first tries for a direct transport.
type skywireDialer struct {
	ensureTransport func(context.Context, cipher.PubKey) error
}

// DialStream dials pk:port over skynet and wraps errors so MultiDialer's output names
// skynet.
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

// directAttemptShare gives the direct transport attempt 1/3 of the dial time, leaving the
// rest for a routed dial.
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

// skywireConnPK extracts the remote PK. It must accept both appnet.Addr (direct) and
// routing.Addr (route group), and reject all others.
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

// startSkywirePtyListener serves dmsgpty over skynet, waiting for the networker that
// initRouter may register later. It returns a cancel-and-wait func.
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

// buildDmsgptyDialer returns the dmsgpty MultiDialer: skywire first, dmsg as fallback.
// ensureTransport may be nil.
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

// skynetWaitDialer gives up after wait so the next strategy runs. service is named in the
// fallback log.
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
