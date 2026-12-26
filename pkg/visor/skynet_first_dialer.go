// Package visor pkg/visor/skynet_first_dialer.go c3-vis-core
// SkynetFirstUIDialer tries the router for dmsgpty UI dials and falls back to dmsg. The host
// listens on both at one port, and skynet needs a shared transport.
package visor

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/routing"
)

// skynetFirstDialTimeout caps the skynet attempt, short enough to keep the UI responsive.
const skynetFirstDialTimeout = 2 * time.Second

// dmsgFallbackDialTimeout caps the dmsg fallback so the UI cannot hang at "Dialing…".
const dmsgFallbackDialTimeout = 15 * time.Second

// errNilDmsgClient guards against SkynetFirstUIDialer being constructed
// without the dmsg fallback in place.
var errNilDmsgClient = errors.New("skynet-first ui dialer: nil dmsg client")

type skynetFirstUIDialer struct {
	dmsgC *dmsg.Client
	rAddr dmsg.Addr
}

// Compile-time check that the dialer satisfies the scheme-aware interface the
// pty UI handler probes for via ?scheme=.
var _ pty.SchemeUIDialer = (*skynetFirstUIDialer)(nil)

// SkynetFirstUIDialer returns a dmsgpty UIDialer that prefers skynet and needs dmsgC as
// fallback.
func SkynetFirstUIDialer(dmsgC *dmsg.Client, rAddr dmsg.Addr) pty.UIDialer {
	return &skynetFirstUIDialer{
		dmsgC: dmsgC,
		rAddr: rAddr,
	}
}

func (d *skynetFirstUIDialer) Dial() (net.Conn, error) {
	if d.dmsgC == nil {
		return nil, errNilDmsgClient
	}

	// appnet.DialContext may ignore cancel, so bound it with a timer. A late conn is closed by
	// the leftover goroutine.
	type skyResult struct {
		conn net.Conn
		err  error
	}
	skyCh := make(chan skyResult, 1)
	go func() {
		skyAddr := appnet.Addr{
			Net:    appnet.TypeSkynet,
			PubKey: d.rAddr.PK,
			Port:   routing.Port(d.rAddr.Port),
		}
		skyCtx, skyCancel := context.WithTimeout(context.Background(), skynetFirstDialTimeout)
		defer skyCancel()
		conn, err := appnet.DialContext(skyCtx, skyAddr)
		select {
		case skyCh <- skyResult{conn, err}:
		default:
			// Outer waiter gave up; clean up the conn rather than
			// leaking it past this goroutine's lifetime.
			if err == nil && conn != nil {
				_ = conn.Close() //nolint:errcheck
			}
		}
	}()

	select {
	case r := <-skyCh:
		if r.err == nil {
			return r.conn, nil
		}
	case <-time.After(skynetFirstDialTimeout):
		// Skynet attempt exceeded its budget — fall through to dmsg.
	}

	// Bounded so the UI gets an error rather than hanging.
	dmsgCtx, dmsgCancel := context.WithTimeout(context.Background(), dmsgFallbackDialTimeout)
	defer dmsgCancel()
	return d.dmsgC.Dial(dmsgCtx, d.rAddr)
}

// DialScheme implements pty.SchemeUIDialer. "dmsg" skips skynet (for a wedged route),
// "skynet" has no fallback, and anything else is skynet first.
func (d *skynetFirstUIDialer) DialScheme(scheme string) (net.Conn, error) {
	switch scheme {
	case "dmsg":
		if d.dmsgC == nil {
			return nil, errNilDmsgClient
		}
		ctx, cancel := context.WithTimeout(context.Background(), dmsgFallbackDialTimeout)
		defer cancel()
		return d.dmsgC.Dial(ctx, d.rAddr)
	case "skynet":
		ctx, cancel := context.WithTimeout(context.Background(), skynetFirstDialTimeout)
		defer cancel()
		return appnet.DialContext(ctx, appnet.Addr{
			Net:    appnet.TypeSkynet,
			PubKey: d.rAddr.PK,
			Port:   routing.Port(d.rAddr.Port),
		})
	default:
		return d.Dial()
	}
}

func (d *skynetFirstUIDialer) AddrString() string {
	return d.rAddr.String()
}
